// SPDX-License-Identifier: MIT

package cli

import (
	"archive/zip"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

const (
	archiveFormat        = "nss-nemo-archive"
	archiveFormatVersion = 8
	archiveManifestName  = "manifest.json"
)

// Archive members are discovered from the database directory. Engine files use
// fixed extensions; custom tablespaces and LOG archive files are included too.
var archiveExtensions = map[string]bool{".ms": true, ".nm": true, ".jb": true, ".mq": true, ".lg": true, ".kv": true}

func archiveMemberNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !archiveExtensions[strings.ToLower(filepath.Ext(name))] {
			continue
		}
		if strings.HasSuffix(name, ".tmp") || strings.Contains(name, ".vacuum") {
			continue
		}
		if !allowedArchiveMember(name) {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

type archiveFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type archiveManifest struct {
	Format         string        `json:"format"`
	FormatVersion  int           `json:"format_version"`
	EngineVersion  string        `json:"engine_version"`
	ContentVersion uint64        `json:"content_version"`
	DatabaseID     string        `json:"database_id"`
	PageSize       uint32        `json:"page_size"`
	DataSize       int64         `json:"data_size"`
	DataSHA256     string        `json:"data_sha256"`
	CreatedAt      string        `json:"created_at"`
	Files          []archiveFile `json:"files"`
}

func runArchive(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("archive", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outPath := fs.String("o", "", "archive path (default <db>-v<version>-<sha8>.nmz)")
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	dbArg := fs.Arg(0)
	if dbArg == "" {
		fmt.Fprintln(stderr, "archive: database argument is required")
		return exitUsage
	}
	target, err := parseDBTarget(dbArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	dir := target.dir
	if _, err := os.Stat(filepath.Join(dir, "main.nm")); err != nil {
		printError(stderr, fmt.Errorf("archive: %s: %w", dir, err))
		return exitError
	}

	target.opts.Lock = true
	db, err := engine.OpenWithOptions(dir, target.opts)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	version := db.ContentVersion()
	if err := db.Checkpoint(); err != nil {
		_ = db.Close()
		printError(stderr, err)
		return exitError
	}
	if err := db.Close(); err != nil {
		printError(stderr, err)
		return exitError
	}

	dataPath := filepath.Join(dir, "main.nm")
	digest, err := hashFile(dataPath)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	st, err := os.Stat(dataPath)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	pageSize, dbID, created, err := readDatabaseHeader(dataPath)
	if err != nil {
		printError(stderr, err)
		return exitError
	}

	manifest := archiveManifest{
		Format:         archiveFormat,
		FormatVersion:  archiveFormatVersion,
		EngineVersion:  engine.EngineVersion(),
		ContentVersion: version,
		DatabaseID:     dbID,
		PageSize:       pageSize,
		DataSize:       st.Size(),
		DataSHA256:     digest,
		CreatedAt:      created,
	}
	names, err := archiveMemberNames(dir)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	for _, name := range names {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			printError(stderr, err)
			return exitError
		}
		if info.IsDir() {
			continue
		}
		sum, err := hashFile(path)
		if err != nil {
			printError(stderr, err)
			return exitError
		}
		manifest.Files = append(manifest.Files, archiveFile{
			Name: name, Size: info.Size(), SHA256: sum,
		})
	}

	dest := *outPath
	if dest == "" {
		name := filepath.Base(dir)
		dest = fmt.Sprintf("%s-v%d-%s.nmz", name, version, digest[:8])
	}
	if err := writeArchive(dest, dir, manifest, stdout); err != nil {
		printError(stderr, err)
		return exitError
	}
	return exitOK
}

func writeArchive(dest, dir string, manifest archiveManifest, stdout io.Writer) error {
	if abs, err := filepath.Abs(dest); err == nil {
		dest = abs
	}
	tmp := dest + ".tmp"
	defer os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	zw.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(w, 5)
	})
	fixed := time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
	writeEntry := func(name string, data []byte) error {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: fixed}
		h.SetMode(0o644)
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}

	names := make([]string, 0, len(manifest.Files))
	for _, entry := range manifest.Files {
		names = append(names, entry.Name)
	}
	sort.Strings(names)
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
		if err := writeEntry(name, b); err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
	}
	mb, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		_ = zw.Close()
		_ = f.Close()
		return err
	}
	if err := writeEntry(archiveManifestName, mb); err != nil {
		_ = zw.Close()
		_ = f.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// Windows cannot rename over an existing file.
	if _, err := os.Stat(dest); err == nil {
		if err := os.Remove(dest); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "archived %s\n", dest)
	return nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// readDatabaseHeader reads only the immutable header fields from page 0. The
// offsets are part of the documented .nm format, not engine internals.
func readDatabaseHeader(path string) (pageSize uint32, dbID string, created string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", "", err
	}
	defer f.Close()
	b := make([]byte, 40)
	if _, err := io.ReadFull(f, b); err != nil {
		return 0, "", "", fmt.Errorf("read database header: %w", err)
	}
	pageSize = binary.LittleEndian.Uint32(b[12:16])
	dbID = hex.EncodeToString(b[16:32])
	created = time.Unix(int64(binary.LittleEndian.Uint64(b[32:40])), 0).UTC().Format(time.RFC3339)
	return pageSize, dbID, created, nil
}

func isArchivePath(arg string) bool {
	return strings.HasSuffix(strings.ToLower(arg), ".nmz")
}

func openArchive(arg string) (*zip.ReadCloser, *archiveManifest, map[string]*zip.File, error) {
	path, err := resolvePath(arg)
	if err != nil {
		return nil, nil, nil, err
	}
	// An .nmz may live outside the .nemo shortcut; try the literal path too.
	if _, err := os.Stat(path); err != nil {
		if _, litErr := os.Stat(arg); litErr == nil {
			path = arg
		}
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("open archive %s: %w", path, err)
	}
	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		files[f.Name] = f
	}
	mf := files[archiveManifestName]
	if mf == nil {
		_ = zr.Close()
		return nil, nil, nil, fmt.Errorf("archive %s has no %s", path, archiveManifestName)
	}
	rc, err := mf.Open()
	if err != nil {
		_ = zr.Close()
		return nil, nil, nil, err
	}
	defer rc.Close()
	var manifest archiveManifest
	if err := json.NewDecoder(rc).Decode(&manifest); err != nil {
		_ = zr.Close()
		return nil, nil, nil, fmt.Errorf("read manifest: %w", err)
	}
	if manifest.Format != archiveFormat || (manifest.FormatVersion < 2 || manifest.FormatVersion > archiveFormatVersion) {
		_ = zr.Close()
		return nil, nil, nil, fmt.Errorf("unsupported archive format %q version %d", manifest.Format, manifest.FormatVersion)
	}
	return zr, &manifest, files, nil
}
