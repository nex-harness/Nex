package workspacesync

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// PackFilesArchive packs non-git workDir contents into outPath (.tar.gz), excluding sensitive files,
// .git metadata, and build/dependency cache directories.
func PackFilesArchive(ctx context.Context, workDir, outPath string, maxBytes int64) error {
	absRoot, err := filepath.Abs(workDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()

	gz := gzip.NewWriter(f)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()

	var totalRaw int64
	return filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, err := filepath.Rel(absRoot, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash == ".git" || strings.HasPrefix(relSlash, ".git/") ||
			IsSensitivePath(relSlash) || IsBuildCachePath(relSlash, nil) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// Never follow symlinks blindly out of root.
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			totalRaw += info.Size()
			if maxBytes > 0 && totalRaw > maxBytes {
				return fmt.Errorf("archive exceeds max size (%d bytes)", maxBytes)
			}
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = relSlash
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		src, err := os.Open(p)
		if err != nil {
			return err
		}
		_, cpErr := io.Copy(tw, src)
		_ = src.Close()
		return cpErr
	})
}

// ExtractFilesArchive safely extracts a .tar.gz archive produced by PackFilesArchive into targetDir
// with path-traversal protection and sensitive-file re-verification.
func ExtractFilesArchive(ctx context.Context, archivePath, targetDir string, preserveCache bool) error {
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absTarget, 0o755); err != nil {
		return err
	}
	if !preserveCache {
		entries, _ := os.ReadDir(absTarget)
		for _, ent := range entries {
			_ = os.RemoveAll(filepath.Join(absTarget, ent.Name()))
		}
	}

	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		clean := filepath.Clean(filepath.FromSlash(hdr.Name))
		if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") || IsSensitivePath(hdr.Name) {
			continue
		}
		dest := filepath.Join(absTarget, clean)
		if !strings.HasPrefix(dest, absTarget+string(filepath.Separator)) && dest != absTarget {
			return fmt.Errorf("archive entry escapes target directory: %s", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o755)
			if err != nil {
				return err
			}
			_, cpErr := io.Copy(out, tr)
			_ = out.Close()
			if cpErr != nil {
				return cpErr
			}
		}
	}
	return nil
}
