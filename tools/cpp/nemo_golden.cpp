// Compatibility helper for C++ <-> Go checks.
//
// Usage:
//   nemo_golden create <dir>            create data.nm/WAL/master.nm with C++
//   nemo_golden read   <dir>            print golden rows from either engine
//   nemo_golden sql    <dir> <sql>      execute SQL, print rows/OK/ERROR
//   nemo_golden crash  <dir> <sql>      execute SQL and exit without close()

#include <nemo/api/connection.hpp>
#include <nemo/nemo.hpp>

#include <cctype>
#include <chrono>
#include <cstdlib>
#include <filesystem>
#include <iostream>
#include <string>
#include <utility>
#include <vector>

namespace {

std::string trim(std::string_view text) {
    auto first = text.find_first_not_of(" \t\r\n");
    if (first == std::string_view::npos) return {};
    auto last = text.find_last_not_of(" \t\r\n");
    return std::string(text.substr(first, last - first + 1));
}

std::vector<std::string> split_statements(const std::string& sql) {
    std::vector<std::string> out;
    std::size_t start = 0;
    while (start <= sql.size()) {
        auto pos = sql.find(';', start);
        auto part = trim(std::string_view(sql).substr(
            start, pos == std::string::npos ? std::string::npos : pos - start));
        if (!part.empty()) out.push_back(part);
        if (pos == std::string::npos) break;
        start = pos + 1;
    }
    return out;
}

bool printed_error = false;

void print_error(std::string_view stage, std::string_view detail) {
    printed_error = true;
    std::cout << "ERROR " << stage << ": " << detail << "\n";
}

template <typename T>
int run(nemo::Result<T> opened, const std::string& mode, const std::string& sql) {
    if (!opened) {
        print_error("open", nemo::to_string(opened.error()));
        return 0;
    }
    auto db = std::move(opened.value());
    auto connected = db.connect({});
    if (!connected) {
        print_error("connect", nemo::to_string(connected.error()));
        return 0;
    }
    auto conn = std::move(connected.value());

    auto finish = [&]() -> int {
        auto closed = db.close();
        if (!closed) {
            const bool had_prior_error = printed_error;
            print_error("close", nemo::to_string(closed.error()));
            // A failed statement may leave the C++ engine unable to close
            // cleanly. The helper reports both errors but still exits with a
            // normal status so the differential runner can categorize them.
            return had_prior_error ? 0 : 1;
        }
        return 0;
    };

    if (mode == "create") {
        for (const auto* stmt : {
                 "CREATE TABLE golden (id INTEGER, name TEXT)",
                 "INSERT INTO golden VALUES (1, 'alpha')",
                 "INSERT INTO golden VALUES (2, 'beta')",
             }) {
            auto result = conn.execute(stmt);
            if (!result) {
                print_error("create", nemo::to_string(result.error()));
                return 1;
            }
        }
        auto cp = db.checkpoint();
        if (!cp) {
            print_error("checkpoint", nemo::to_string(cp.error()));
            return 1;
        }
        return finish();
    }

    if (mode == "read") {
        auto result = conn.execute("SELECT id, name FROM golden ORDER BY id");
        if (!result) {
            print_error("select", nemo::to_string(result.error()));
            return 1;
        }
        auto rows = std::move(result.value());
        while (auto row = rows.next()) {
            std::cout << row->get(0).to_string() << "|" << row->get(1).to_string() << "\n";
        }
        return finish();
    }

    if (mode == "bench") {
        using Clock = std::chrono::steady_clock;
        const unsigned long rows = std::stoul(sql);
        auto elapsed_ms = [](Clock::time_point a, Clock::time_point b) {
            return std::chrono::duration<double, std::milli>(b - a).count();
        };

        auto t0 = Clock::now();
        auto created = conn.execute("CREATE TABLE bench (id INTEGER, name TEXT, value DOUBLE)");
        if (!created) {
            print_error("bench", nemo::to_string(created.error()));
            return finish();
        }
        for (unsigned long i = 1; i <= rows; ++i) {
            const std::string stmt = "INSERT INTO bench VALUES (" + std::to_string(i) +
                                     ", 'row_" + std::to_string(i) + "', " +
                                     std::to_string(static_cast<double>(i) * 1.5) + ")";
            auto inserted = conn.execute(stmt);
            if (!inserted) {
                print_error("bench", nemo::to_string(inserted.error()));
                return finish();
            }
        }
        auto t1 = Clock::now();
        auto cp = db.checkpoint();
        if (!cp) {
            print_error("checkpoint", nemo::to_string(cp.error()));
            return finish();
        }
        auto t2 = Clock::now();

        auto agg = conn.execute("SELECT COUNT(*), SUM(value) FROM bench");
        if (!agg) {
            print_error("bench", nemo::to_string(agg.error()));
            return finish();
        }
        auto agg_rows = std::move(agg.value());
        while (auto row = agg_rows.next()) {
            (void)row;
        }
        auto t3 = Clock::now();

        auto scan = conn.execute("SELECT id, name FROM bench ORDER BY id");
        if (!scan) {
            print_error("bench", nemo::to_string(scan.error()));
            return finish();
        }
        auto scan_rows = std::move(scan.value());
        unsigned long scanned = 0;
        while (auto row = scan_rows.next()) {
            (void)row;
            ++scanned;
        }
        auto t4 = Clock::now();

        std::cout << "insert_ms=" << elapsed_ms(t0, t1) << "\n"
                  << "checkpoint_ms=" << elapsed_ms(t1, t2) << "\n"
                  << "aggregate_ms=" << elapsed_ms(t2, t3) << "\n"
                  << "scan_ms=" << elapsed_ms(t3, t4) << "\n"
                  << "scanned=" << scanned << "\n";
        return finish();
    }

    if (mode == "bench_read") {
        using Clock = std::chrono::steady_clock;
        auto elapsed_ms = [](Clock::time_point a, Clock::time_point b) {
            return std::chrono::duration<double, std::milli>(b - a).count();
        };

        auto t0 = Clock::now();
        auto agg = conn.execute("SELECT COUNT(*), SUM(value) FROM bench");
        if (!agg) {
            print_error("bench_read", nemo::to_string(agg.error()));
            return finish();
        }
        auto agg_rows = std::move(agg.value());
        std::string sum;
        while (auto row = agg_rows.next()) {
            if (sum.empty()) sum = row->get(1).to_string();
        }
        auto t1 = Clock::now();

        auto scan = conn.execute("SELECT id, name FROM bench ORDER BY id");
        if (!scan) {
            print_error("bench_read", nemo::to_string(scan.error()));
            return finish();
        }
        auto scan_rows = std::move(scan.value());
        unsigned long scanned = 0;
        while (auto row = scan_rows.next()) {
            (void)row;
            ++scanned;
        }
        auto t2 = Clock::now();

        std::cout << "aggregate_ms=" << elapsed_ms(t0, t1) << "\n"
                  << "scan_ms=" << elapsed_ms(t1, t2) << "\n"
                  << "scanned=" << scanned << "\n"
                  << "sum=" << sum << "\n";
        return finish();
    }

    if (mode == "sql" || mode == "crash") {
        if (mode == "crash") {
            for (const auto& stmt : split_statements(sql)) {
                auto result = conn.execute(stmt);
                if (!result) {
                    print_error("execute", nemo::to_string(result.error()));
                    return finish();
                }
            }
            std::cout << "CRASH\n" << std::flush;
            std::_Exit(0);
        }
        auto result = conn.execute(sql);
        if (!result) {
            print_error("execute", nemo::to_string(result.error()));
            return finish();
        }
        auto rows = std::move(result.value());
        if (rows.has_rows()) {
            const auto columns = rows.columns();
            while (auto row = rows.next()) {
                for (std::size_t i = 0; i < columns.size(); ++i) {
                    if (i) std::cout << "|";
                    std::cout << row->get(i).to_string();
                }
                std::cout << "\n";
            }
        } else {
            std::cout << "OK " << rows.affected_rows() << "\n";
        }
        return finish();
    }

    print_error("mode", mode);
    return 2;
}

} // namespace

int main(int argc, char** argv) {
    if (argc < 3 || argc > 4) {
        std::cerr << "usage: nemo_golden create|read|sql|crash|bench|bench_read <dir> [arg]\n";
        return 2;
    }
    const std::string mode = argv[1];
    const std::filesystem::path dir = argv[2];
    const std::string sql = argc == 4 ? argv[3] : std::string{};
    std::filesystem::create_directories(dir);
    const std::string data_path = (dir / "data.nm").string();

    nemo::DatabaseConfig config;
    config.buffer_pool_size = 32ULL * 1024ULL * 1024ULL;

    if (mode == "create" || mode == "bench") {
        std::error_code ec;
        std::filesystem::remove(data_path, ec);
        std::filesystem::remove(dir / "master.nm", ec);
        std::filesystem::remove_all(dir / "wal", ec);
        return run(nemo::Database::create(data_path, config), mode, sql);
    }
    if (mode == "read" || mode == "sql" || mode == "crash" || mode == "bench_read") {
        return run(nemo::Database::open(data_path, config), mode, sql);
    }
    std::cerr << "unknown mode: " << mode << "\n";
    return 2;
}
