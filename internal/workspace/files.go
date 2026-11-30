package workspace

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// The folder of a role is written by its agent as well, which may put links
// there. So the flow reads and writes it through an os.Root, which no link
// leads out of, and copies files only, not what a link names.

// fileMost is the largest file that the flow copies.
const fileMost = 4 << 20

// openRoot opens a folder, which it makes when it is not there.
func openRoot(dir string) (*os.Root, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return os.OpenRoot(dir)
}

// copyTree copies the regular files under from in src to to in dst, and
// gives their paths below from. A folder that is not there has none. skip
// leaves out a file or a folder, by that path.
func copyTree(src *os.Root, from string, dst *os.Root, to string, skip func(rel string) bool) ([]string, error) {
	var copied []string
	err := fs.WalkDir(src.FS(), from, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			if name == from && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(name, from), "/")
		switch {
		case rel == "":
			return nil
		case skip != nil && skip(rel):
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		case !d.Type().IsRegular():
			return nil
		}
		if err := copyFile(src, name, dst, path.Join(to, rel)); err != nil {
			return err
		}
		copied = append(copied, rel)
		return nil
	})
	return copied, err
}

// copyFile copies a regular file, with whether it runs.
func copyFile(src *os.Root, from string, dst *os.Root, to string) error {
	b, err := readFile(src, from)
	if err != nil {
		return err
	}
	info, err := src.Lstat(from)
	if err != nil {
		return err
	}
	return writeFile(dst, to, b, 0o644|info.Mode().Perm()&0o111)
}

// readFile reads a regular file that is not too large.
func readFile(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	switch {
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("%s is not a file", name)
	case info.Size() > fileMost:
		return nil, fmt.Errorf("%s is larger than %d MiB", name, fileMost>>20)
	}
	return root.ReadFile(name)
}

// writeFile writes a file whole, in place of what is there, also of a link.
func writeFile(root *os.Root, name string, b []byte, mode os.FileMode) error {
	if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
		return err
	}
	tmp := path.Join(path.Dir(name), ".new-"+rand.Text())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}

// treeDigest is a digest of the names, modes, and content of the files
// under dir, with where its links go.
func treeDigest(dir string, skip func(rel string) bool) (string, error) {
	var lines []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir && errors.Is(err, fs.ErrNotExist) {
				return filepath.SkipAll
			}
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil || d.IsDir() || skip != nil && skip(rel) {
			return err
		}
		sum := ""
		if d.Type()&fs.ModeSymlink != 0 {
			sum, err = os.Readlink(path)
		} else {
			var b []byte
			b, err = os.ReadFile(path)
			h := sha256.Sum256(b)
			sum = hex.EncodeToString(h[:])
		}
		info, ierr := d.Info()
		if err := errors.Join(err, ierr); err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("%s %s %s", rel, info.Mode(), sum))
		return nil
	})
	if err != nil {
		return "", err
	}
	slices.Sort(lines)
	h := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(h[:]), nil
}
