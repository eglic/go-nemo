// Golden-file helper for C++ <-> Go database compatibility checks.
//
// Usage:
//   nemo_golden create <dir>   create data.nm/WAL/master.nm with C++
//   nemo_golden read   <dir>   print rows from a database created by either engine

#include <nemo/api/connection.hpp>
#include <nemo/nemo.hpp>

#include <filesystem>
#include <iostream>
#include <string>
#include <utility>

namespace {

bool exec(nemo::api::Connection& conn, const std::string& sql) {
    auto result = conn.execute(sql);
    if (!result) {
        std::cerr << "execute failed: " << sql << " -> "
                  << nemo::to_string(result.error()) << "\n";
        return false;
    }
    return true;
}

template <typename T>
int run(nemo::Result<T> opened, const std::string& mode) {
    if (!opened) {
        std::cerr << "open failed: " << nemo::to_string(opened.error()) << "\n";
        return 1;
    }
    auto db = std::move(opened.value());
    auto connected = db.connect({});
    if (!connected) {
        std::cerr << "connect failed: " << nemo::to_string(connected.error()) << "\n";
        return 1;
    }
    auto conn = std::move(connected.value());

    if (mode == "create") {
        if (!exec(conn, "CREATE TABLE golden (id INTEGER, name TEXT)")) return 1;
        if (!exec(conn, "INSERT INTO golden VALUES (1, 'alpha')")) return 1;
        if (!exec(conn, "INSERT INTO golden VALUES (2, 'beta')")) return 1;
        auto cp = db.checkpoint();
        if (!cp) {
            std::cerr << "checkpoint failed: " << nemo::to_string(cp.error()) << "\n";
            return 1;
        }
    } else {
        auto result = conn.execute("SELECT id, name FROM golden ORDER BY id");
        if (!result) {
            std::cerr << "select failed: " << nemo::to_string(result.error()) << "\n";
            return 1;
        }
        while (auto row = result.value().next()) {
            std::cout << row->get(0).to_string() << "|" << row->get(1).to_string() << "\n";
        }
    }
    auto closed = db.close();
    if (!closed) {
        std::cerr << "close failed: " << nemo::to_string(closed.error()) << "\n";
        return 1;
    }
    return 0;
}

} // namespace

int main(int argc, char** argv) {
    if (argc != 3) {
        std::cerr << "usage: nemo_golden create|read <dir>\n";
        return 2;
    }
    const std::string mode = argv[1];
    const std::filesystem::path dir = argv[2];
    std::filesystem::create_directories(dir);
    const std::string data_path = (dir / "data.nm").string();

    nemo::DatabaseConfig config;
    config.buffer_pool_size = 32ULL * 1024ULL * 1024ULL;

    if (mode == "create") {
        std::error_code ec;
        std::filesystem::remove(data_path, ec);
        return run(nemo::Database::create(data_path, config), mode);
    }
    if (mode == "read") {
        return run(nemo::Database::open(data_path, config), mode);
    }
    std::cerr << "unknown mode: " << mode << "\n";
    return 2;
}
