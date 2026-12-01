//go:build !unix

package traffic

import (
	"fmt"
	"os"
	"path/filepath"
)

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
	return nil
}

func verifyCAEntry(name string, fi os.FileInfo) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlinked CA artifact %s", name)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("CA artifact %s is not a regular file", name)
	}
	return nil
}

func restrictCAKeyFile(f *os.File, fi os.FileInfo) error {
	return verifyCAEntry(caKeyName, fi)
}

func restrictCAKey(dir string) error {
	return checkCATree(dir)
}
