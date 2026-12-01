//go:build unix

package traffic

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// checkCATree verifies without following symlinks that existing traffic/CA
// directories are real directories and existing CA artifacts are regular files
// with a single link.
func checkCATree(dir string) error {
	for _, sub := range []string{dir, filepath.Join(dir, "_index"), filepath.Join(dir, "_blobs"), filepath.Join(dir, caDirName)} {
		fi, err := os.Lstat(sub)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlinked traffic directory %s", sub)
		}
		if !fi.IsDir() {
			return fmt.Errorf("traffic path %s is not a directory", sub)
		}
	}
	caDir := filepath.Join(dir, caDirName)
	for _, name := range []string{caKeyName, caCertName, caCerName} {
		p := filepath.Join(caDir, name)
		fi, err := os.Lstat(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if err := verifyCAEntry(name, fi); err != nil {
			return err
		}
	}
	return nil
}

func verifyCAEntry(name string, fi os.FileInfo) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlinked CA artifact %s", name)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("CA artifact %s is not a regular file", name)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink != 1 {
		return fmt.Errorf("refusing hard-linked CA artifact %s (nlink=%d)", name, st.Nlink)
	}
	return nil
}

func restrictCAKeyFile(f *os.File, fi os.FileInfo) error {
	if err := verifyCAEntry(caKeyName, fi); err != nil {
		return err
	}
	if fi.Mode().Perm()&0o077 != 0 || fi.Mode().Perm() != 0o600 {
		return f.Chmod(0o600)
	}
	return nil
}

func restrictCAKey(dir string) error {
	if err := checkCATree(dir); err != nil {
		return err
	}
	caRoot, err := os.OpenRoot(filepath.Join(dir, caDirName))
	if err != nil {
		return err
	}
	defer caRoot.Close()

	f, err := caRoot.OpenFile(caKeyName, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	return restrictCAKeyFile(f, fi)
}
