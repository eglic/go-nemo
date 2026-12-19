// SPDX-License-Identifier: MIT

package engine

import (
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

// bumpContentVersion records one committed mutation in the database header.
// Checkpoints and read-only opens do not call this.
func (d *DB) bumpContentVersion() error {
	d.contentVersion++
	d.nemo.pf.header.ContentVersion = d.contentVersion
	return d.nemo.pf.flushHeader()
}

// ContentVersion returns the committed content version of the database.
func (d *DB) ContentVersion() uint64 { return d.contentVersion }

// engineVersionString is the SQL-visible engine version string.
const (
	ProductName         = "nemo"
	engineVersionString = ProductName + "/0.4.0"
)

const (
	// DefaultEngineIdleTime is the default engine keep-alive after the last
	// managedRuntime reference is released, in seconds.
	DefaultEngineIdleTime int64 = 5
	// MaxEngineIdleTime is the maximum accepted idle time, in seconds.
	MaxEngineIdleTime int64 = 86400
)

// systemVariable resolves @@name expressions.
func (d *DB) systemVariable(name string) (Value, bool) {
	dbName := filepath.Base(d.dir)
	switch strings.ToLower(name) {
	case "@@content_version":
		return IntValue(int64(d.contentVersion)), true
	case "@@error_log":
		if d.errorLogOn.Load() {
			return IntValue(1), true
		}
		return IntValue(0), true
	case "@@point_precision":
		return IntValue(int64(d.pointPrecision.Load())), true
	case "@@decimal_precision":
		return IntValue(int64(d.decimalPrecision.Load())), true
	case "@@length_strict":
		if d.lengthStrict.Load() {
			return StringValue("on"), true
		}
		return StringValue("off"), true
	case "@@engine_idle_time":
		return IntValue(d.engineIdleTime.Load()), true
	case "@@timezone":
		return StringValue(d.timezoneName()), true
	case "@@nemo_page_size":
		return IntValue(int64(d.nemo.pf.pageSize)), true
	case "@@json_page_size":
		return IntValue(int64(d.jsonPageSize())), true
	case "@@fifo_page_size":
		return IntValue(int64(d.fifoPageSize())), true
	case "@@nemo_cache_size":
		return IntValue(int64(NemoCacheBytes)), true
	case "@@json_cache_size":
		return IntValue(int64(JSONCacheBytes)), true
	case "@@fifo_cache_size":
		return IntValue(int64(FIFOCacheBytes)), true
	case "@@auto_mount_sqlite":
		return IntValue(int64(d.AutoMountSQLite())), true
	case "@@kv_fsync_gate":
		return IntValue(int64(d.kvFsyncGate.Load())), true
	case "@@kv_garbage_percent":
		return IntValue(int64(d.kvGarbagePercent)), true
	case "@@engine_version":
		return StringValue(engineVersionString), true
	case "@@database_name":
		return StringValue(dbName), true
	case "@@database_path":
		return StringValue(d.dir), true
	case "@@database_date":
		return StringValue(time.Unix(int64(d.nemo.pf.header.CreationTimestamp), 0).Format("2006-01-02")), true
	case "@@password_salt":
		if !d.secretsVisible.Load() {
			return StringValue("****************"), true
		}
		return StringValue(d.passwordSalt), true
	case "@@database_size":
		var total int64
		_ = filepath.WalkDir(d.dir, func(_ string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return nil
			}
			if info, err := entry.Info(); err == nil {
				total += info.Size()
			}
			return nil
		})
		return IntValue(total), true
	}
	return NullValue(), false
}

// SystemVariable is one SQL-visible @@variable for introspection.
type SystemVariable struct {
	Name     string
	Value    string
	Writable bool
	Purpose  string
}

// systemVariablePurposes documents each @@variable in the web variables page.
// Keep in sync with docs/sql.md §系统变量.
var systemVariablePurposes = map[string]string{
	"content_version":    "当前内容版本，DDL 变更时递增",
	"error_log":          "错误日志开关，控制 error.log 是否记录执行错误",
	"point_precision":    "POINT 坐标的显示精度",
	"decimal_precision":  "NUMERIC/DECIMAL 的显示精度",
	"length_strict":      "长度检查开关：on 超长报错，off 静默截断",
	"engine_idle_time":   "Runtime 最后一个引用关闭后引擎的空闲保活秒数",
	"timezone":           "数据库全局浮动时区，由 nemo.cnf 的 timezone 决定",
	"nemo_page_size":     "main.nm 的页大小（字节）",
	"json_page_size":     "main.jb 的页大小（字节）",
	"fifo_page_size":     "main.mq 的页大小（字节）",
	"nemo_cache_size":    "NEMO 页缓存字节预算，进程启动时读取",
	"json_cache_size":    "JSON 页缓存字节预算，进程启动时读取",
	"fifo_cache_size":    "FIFO 页缓存字节预算，进程启动时读取",
	"kv_fsync_gate":      "KV AOF 的 fsync 阈值，可在线调整",
	"kv_garbage_percent": "KV 垃圾比例达到该阈值时触发自动压缩",
	"engine_version":     "引擎版本字符串",
	"database_name":      "数据库目录名",
	"database_path":      "数据库目录路径",
	"database_date":      "数据库创建日期",
	"database_size":      "数据库目录占用字节数",
	"password_salt":      "16 位口令盐，用于 PASSWD 摘要；Web 与 database/sql 下打码显示",
}

// SystemVariables returns the current database-level variables. The order is
// stable so web pages and tooling can render it directly.
func (d *DB) SystemVariables() []SystemVariable {
	names := []string{"content_version", "error_log", "point_precision", "decimal_precision", "length_strict", "engine_idle_time", "timezone", "nemo_page_size", "json_page_size", "fifo_page_size", "nemo_cache_size", "json_cache_size", "fifo_cache_size", "kv_fsync_gate", "kv_garbage_percent", "engine_version", "database_name", "database_path", "database_date", "database_size", "password_salt"}
	out := make([]SystemVariable, 0, len(names))
	for _, name := range names {
		v, ok := d.systemVariable("@@" + name)
		if !ok {
			continue
		}
		out = append(out, SystemVariable{
			Name: "@@" + name, Value: v.String(), Purpose: systemVariablePurposes[name],
			Writable: name == "error_log" || name == "point_precision" || name == "decimal_precision" || name == "length_strict" || name == "engine_idle_time" || name == "kv_fsync_gate",
		})
	}
	return out
}

// EngineIdleTime returns how long the managed runtime keeps the engine open
// after its last reference is closed.
func (d *DB) EngineIdleTime() time.Duration {
	return time.Duration(d.engineIdleTime.Load()) * time.Second
}

// SetSecretsVisible controls whether @@password_salt is returned in clear.
// database/sql and web leave it masked; the CLI enables it for local dumps.
func (d *DB) SetSecretsVisible(v bool) { d.secretsVisible.Store(v) }
