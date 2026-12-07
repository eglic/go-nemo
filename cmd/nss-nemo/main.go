// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"os"

	"git.ziima.cn/eglic/nss-nemo/internal/cli"
)

func main() {
	os.Exit(cli.Run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
