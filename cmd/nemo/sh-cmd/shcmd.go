// SPDX-License-Identifier: MIT

// Package shcmd 收纳 nemo SQL shell 的点命令（.help/.tables/.use 等），
// 每个命令一个文件，由 Register 注册。
package shcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

// ErrQuit 表示退出交互 shell。
var ErrQuit = errors.New("quit")

// Env 是点命令可访问的会话状态；Schema 由命令修改后回写 shell。
type Env struct {
	DB     *engine.DB
	Schema string
}

// Command 是一个点命令。
type Command struct {
	Name    string
	Aliases []string
	Summary string
	Run     func(ctx context.Context, env *Env, args []string, out io.Writer) error
}

var registry = map[string]Command{}

// Register 注册命令名与别名（小写存储）；同名后注册覆盖前者。
func Register(c Command) {
	if c.Name == "" || c.Run == nil {
		return
	}
	registry[strings.ToLower(c.Name)] = c
	for _, a := range c.Aliases {
		registry[strings.ToLower(a)] = c
	}
}

// Lookup 按命令名找命令。
func Lookup(name string) (Command, bool) {
	c, ok := registry[strings.ToLower(strings.TrimSpace(name))]
	return c, ok
}

// Help 输出命令帮助（按主命令名排序，附 SQL 说明）。
func Help(w io.Writer) {
	seen := map[string]bool{}
	var list []Command
	for _, c := range registry {
		if seen[c.Name] {
			continue
		}
		seen[c.Name] = true
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	fmt.Fprintln(w, "SQL shell commands:")
	for _, c := range list {
		name := c.Name
		if len(c.Aliases) > 0 {
			name += " / " + strings.Join(c.Aliases, " / ")
		}
		fmt.Fprintf(w, "  %-20s %s\n", name, c.Summary)
	}
	fmt.Fprint(w, `
SQL:
  Enter SQL and press Return to execute.
  BEGIN / COMMIT / ROLLBACK manage transactions.
`)
}

// splitQualified 拆 "schema.name"；无前缀默认 main。
func splitQualified(name string) (string, string) {
	if i := strings.IndexByte(name, '.'); i >= 0 {
		return name[:i], name[i+1:]
	}
	return "main", name
}
