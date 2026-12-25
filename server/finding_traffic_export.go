package server

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/evidence"
	"github.com/Autumn-27/artex/report"
)

func writeFindingsEvidenceZip(out io.Writer, findings []*db.DBFinding, stage string, now time.Time) error {
	zw := zip.NewWriter(out)
	if err := writeFindingsZipEntries(zw, findings, stage, now); err != nil {
		zw.Close()
		return err
	}
	return zw.Close()
}

func writeFindingsZipEntries(zw *zip.Writer, findings []*db.DBFinding, stage string, now time.Time) error {
	store := evidence.New(nil, nil, stage) // private export copy; not subject to GC
	evidencePaths := map[string]bool{}
	// entries owns every path written by this export. archive/zip stores a
	// duplicated name twice and extractors keep only the last copy, so a repeated
	// or colliding path would silently drop evidence.
	entries := newZipEntryIndex()
	for _, f := range findings {
		var reportBuf bytes.Buffer
		if err := report.WriteSingleFindingMarkdown(&reportBuf, f, now); err != nil {
			return err
		}
		reportBytes := reportBuf.Bytes()
		name, needWrite := entries.plan(report.FindingFilename(f), contentSum(reportBytes))
		if needWrite {
			w, err := zw.Create(name)
			if err != nil {
				return err
			}
			if _, err = w.Write(reportBytes); err != nil {
				return err
			}
		}
		for _, b := range f.TrafficBindings {
			prefix := fmt.Sprintf("evidence/%d/%d/", f.ID, b.ID)
			if evidencePaths[prefix] {
				continue
			}
			evidencePaths[prefix] = true
			manifest, err := json.Marshal(b)
			if err != nil {
				return err
			}
			manifestPath, needWrite := entries.plan(prefix+"manifest.json", contentSum(manifest))
			if needWrite {
				w, err := zw.Create(manifestPath)
				if err != nil {
					return err
				}
				if _, err = w.Write(manifest); err != nil {
					return err
				}
			}
			for _, side := range []string{"request", "response"} {
				if err := func() error {
					body, _, err := store.OpenBody(b.Snapshot, side)
					if err != nil {
						return err
					}
					defer body.Close()
					head := b.Snapshot.ReqHead
					if side == "response" {
						head = b.Snapshot.RespHead
					}
					headPrefix := strings.TrimRight(head, "\r\n") + "\n\n"
					httpSum, err := streamSum(io.MultiReader(strings.NewReader(headPrefix), body))
					if err != nil {
						return err
					}
					if _, err = body.Seek(0, io.SeekStart); err != nil {
						return err
					}
					if httpPath, needWrite := entries.plan(prefix+side+".http", httpSum); needWrite {
						w, err := zw.Create(httpPath)
						if err != nil {
							return err
						}
						if _, err = io.WriteString(w, headPrefix); err != nil {
							return err
						}
						if _, err = io.Copy(w, body); err != nil {
							return err
						}
					}
					if _, err = body.Seek(0, io.SeekStart); err != nil {
						return err
					}
					binSum, err := streamSum(body)
					if err != nil {
						return err
					}
					if _, err = body.Seek(0, io.SeekStart); err != nil {
						return err
					}
					if binPath, needWrite := entries.plan(prefix+side+".bin", binSum); needWrite {
						w, err := zw.Create(binPath)
						if err != nil {
							return err
						}
						if _, err = io.Copy(w, body); err != nil {
							return err
						}
					}
					return nil
				}(); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// zipEntryIndex owns every path written by one export. archive/zip stores a
// duplicated name twice and extractors keep only the last copy, so a repeated
// or colliding archive path silently drops evidence. The content hash tells a
// harmless repeat apart from a real collision, where two different files would
// otherwise share one name.
type zipEntryIndex struct {
	byPath map[string]string // archive path -> content hash
}

func newZipEntryIndex() *zipEntryIndex {
	return &zipEntryIndex{byPath: map[string]string{}}
}

// plan decides where content goes without writing it. needWrite is false when
// the path already holds identical content; a path holding different content is
// renamed to a free one so the earlier entry is never overwritten.
func (z *zipEntryIndex) plan(archivePath, sum string) (string, bool) {
	if prev, ok := z.byPath[archivePath]; ok {
		if prev == sum {
			return archivePath, false
		}
		ext := path.Ext(archivePath)
		stem := strings.TrimSuffix(archivePath, ext)
		for n := 2; ; n++ {
			candidate := fmt.Sprintf("%s-%d%s", stem, n, ext)
			if existing, taken := z.byPath[candidate]; !taken {
				archivePath = candidate
				break
			} else if existing == sum {
				return candidate, false
			}
		}
	}
	z.byPath[archivePath] = sum
	return archivePath, true
}

func contentSum(content []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(content))
}

func streamSum(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func buildFindingsEvidenceZip(path string, findings []*db.DBFinding, stage string, now time.Time) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	writeErr := writeFindingsEvidenceZip(f, findings, stage, now)
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	// Re-read every compressed entry to validate the finished ZIP, including CRCs,
	// before the caller starts an HTTP download response.
	archive, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer archive.Close()
	for _, entry := range archive.File {
		r, err := entry.Open()
		if err != nil {
			return err
		}
		_, readErr := io.Copy(io.Discard, r)
		if err := errors.Join(readErr, r.Close()); err != nil {
			return err
		}
	}
	return nil
}
