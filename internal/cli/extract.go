// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func runExtract(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("extract", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outArg := fs.String("o", "", "target database directory")
	force := fs.Bool("force", false, "overwrite a non-empty target directory")
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	archiveArg := fs.Arg(0)
	if archiveArg == "" || *outArg == "" {
		fmt.Fprintln(stderr, "extract: archive and -o <dir> are required")
		return exitUsage
	}

	zr, manifest, files, err := openArchive(archiveArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer zr.Close()

	// Verify every declared member before touching the target directory.
	for _, entry := range manifest.Files {
		if !allowedArchiveMember(entry.Name) {
			printError(stderr, fmt.Errorf("extract: unsafe archive member %q", entry.Name))
			return exitError
		}
		zf := files[entry.Name]
		if zf == nil {
			printError(stderr, fmt.Errorf("extract: archive is missing %s", entry.Name))
			return exitError
		}
		if zf.UncompressedSize64 != uint64(entry.Size) {
			printError(stderr, fmt.Errorf("extract: %s size mismatch: archive %d, manifest %d", entry.Name, zf.UncompressedSize64, entry.Size))
			return exitError
		}
		sum, err := hashZipFile(zf)
		if err != nil {
			printError(stderr, err)
			return exitError
		}
		if sum != entry.SHA256 {
			printError(stderr, fmt.Errorf("extract: %s sha256 mismatch", entry.Name))
			return exitError
		}
	}

	dir, err := resolvePath(*outArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	if err := prepareTarget(dir, *force); err != nil {
		printError(stderr, err)
		return exitError
	}
	for _, entry := range manifest.Files {
		zf := files[entry.Name]
		if err := extractZipFile(zf, filepath.Join(dir, entry.Name)); err != nil {
			printError(stderr, err)
			return exitError
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "wal"), 0o755); err != nil {
		printError(stderr, err)
		return exitError
	}
	fmt.Fprintf(stdout, "extracted %s (content_version %d)\n", dir, manifest.ContentVersion)
	return exitOK
}

func allowedArchiveMember(name string) bool {
	if name == "" || name != filepath.Clean(name) || strings.HasPrefix(name, "/") || strings.ContainsAny(name, `/\`) {
		return false
	}
	if strings.HasSuffix(name, ".tmp") || strings.Contains(name, ".vacuum") {
		return false
	}
	if name == "nemo.cnf" || name == "main.kv" {
		return true
	}
	return archiveExtensions[strings.ToLower(filepath.Ext(name))]
}

func prepareTarget(dir string, force bool) error {
	st, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return os.MkdirAll(dir, 0o755)
		}
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("extract: target %s is not a directory", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if !force {
		return fmt.Errorf("extract: target %s is not empty; use --force to overwrite", dir)
	}
	return nil
}

func hashZipFile(zf interface{ Open() (io.ReadCloser, error) }) (string, error) {
	rc, err := zf.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	h := sha256.New()
	if _, err := io.Copy(h, rc); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func extractZipFile(zf interface{ Open() (io.ReadCloser, error) }, dest string) error {
	rc, err := zf.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, rc); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func runArchiveInfo(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("info", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	archiveArg := fs.Arg(0)
	if archiveArg == "" {
		fmt.Fprintln(stderr, "info: archive argument is required")
		return exitUsage
	}
	zr, manifest, files, err := openArchive(archiveArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer zr.Close()
	path, _ := resolvePath(archiveArg)
	if _, err := os.Stat(path); err != nil {
		path = archiveArg
	}
	fmt.Fprintf(stdout, "archive:        %s\n", path)
	fmt.Fprintf(stdout, "format:         %s/%d\n", manifest.Format, manifest.FormatVersion)
	fmt.Fprintf(stdout, "engine:         %s\n", manifest.EngineVersion)
	fmt.Fprintf(stdout, "content_version: %d\n", manifest.ContentVersion)
	fmt.Fprintf(stdout, "database_id:    %s\n", manifest.DatabaseID)
	fmt.Fprintf(stdout, "page_size:      %d\n", manifest.PageSize)
	fmt.Fprintf(stdout, "main.nm:        %d bytes\n", manifest.DataSize)
	if jf, ok := files["main.jb"]; ok {
		fmt.Fprintf(stdout, "main.jb:        %d bytes\n", jf.UncompressedSize64)
	}
	if ff, ok := files["main.mq"]; ok {
		fmt.Fprintf(stdout, "main.mq:        %d bytes\n", ff.UncompressedSize64)
	}
	if kf, ok := files["kv.nm"]; ok {
		fmt.Fprintf(stdout, "kv.nm:          %d bytes\n", kf.UncompressedSize64)
	}
	if kf, ok := files["main.kv"]; ok {
		fmt.Fprintf(stdout, "main.kv:        %d bytes\n", kf.UncompressedSize64)
	}
	if lf, ok := files["main.lg"]; ok {
		fmt.Fprintf(stdout, "main.lg:        %d bytes\n", lf.UncompressedSize64)
	}
	if mf, ok := files["master.ms"]; ok {
		fmt.Fprintf(stdout, "master.ms:      %d bytes\n", mf.UncompressedSize64)
	}
	fmt.Fprintf(stdout, "data_sha256:    %s\n", manifest.DataSHA256)
	fmt.Fprintf(stdout, "created_at:     %s\n", manifest.CreatedAt)
	fmt.Fprintf(stdout, "entries:        %d\n", len(files))
	return exitOK
}
