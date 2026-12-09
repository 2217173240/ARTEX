package server

import (
	"archive/tar"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	pgdb "github.com/Autumn-27/artex/db"
	"github.com/klauspost/compress/zstd"
)

const (
	archiveDirMode        = 0o700
	archiveFileMode       = 0o600
	archiveJSONTempPrefix = ".archive-json-"
	maxArchiveFiles       = 1_000_000
	maxArchiveBytes       = int64(1 << 47) // 128 TiB safety ceiling for corrupt headers.
)

// taskArchiveBeforeOpenHook is an optional test hook invoked with the payload-relative
// name of each regular file immediately before writeTaskArchivePackage opens it,
// allowing deterministic TOCTOU regression tests (always nil in production).
var taskArchiveBeforeOpenHook func(name string)

type archiveFileMove struct {
	Source   string `json:"source"`
	Relative string `json:"relative"`
}

type archiveStageJournal struct {
	ArchiveID int64             `json:"archive_id"`
	TaskID    string            `json:"task_id"`
	Moves     []archiveFileMove `json:"moves"`
}

type archiveRestoreJournal struct {
	ArchiveID int64                 `json:"archive_id"`
	TaskID    int64                 `json:"task_id"`
	Moves     []restoredArchivePath `json:"moves"`
}

type taskArchiveFileStage struct {
	dataDir string
	root    string
	payload string
	journal archiveStageJournal
	done    bool
}

type restoredArchivePath struct {
	Source      string
	Destination string
}

type taskArchiveRestoreFiles struct {
	dataDir   string
	extracted string
	moves     []restoredArchivePath
	done      bool
}

func writeArchiveJSON(path string, value any) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer root.Close()
	return writeRootArchiveJSON(root, filepath.Base(path), value)
}

func writeRootArchiveJSON(root *os.Root, name string, value any) error {
	// Publish completed metadata by rename so existing links are never opened for writing.
	temp := archiveJSONTempPrefix + rand.Text()
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, archiveFileMode)
	if err != nil {
		return err
	}
	if err = json.NewEncoder(file).Encode(value); err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err == nil {
		err = root.Rename(temp, name)
	}
	if err != nil {
		err = errors.Join(err, root.Remove(temp))
	}
	return err
}

func taskArchiveRoot(dataDir string) string {
	return filepath.Join(dataDir, "archives", "tasks")
}

func taskArchivePath(dataDir string, archiveID int64, taskID string) string {
	return filepath.Join(taskArchiveRoot(dataDir), fmt.Sprintf("task-%s-%d.tar.zst", taskID, archiveID))
}

func stageTaskArchiveFiles(dataDir string, archiveID int64, taskID string, explorationID int64) (*taskArchiveFileStage, error) {
	root := filepath.Join(taskArchiveRoot(dataDir), ".staging", strconv.FormatInt(archiveID, 10))
	stage := &taskArchiveFileStage{dataDir: dataDir, root: root, payload: filepath.Join(root, "payload")}
	journalPath := filepath.Join(root, "journal.json")
	if raw, err := os.ReadFile(journalPath); err == nil {
		if err := json.Unmarshal(raw, &stage.journal); err != nil {
			return nil, fmt.Errorf("read task archive staging journal: %w", err)
		}
		if err := validateArchiveStageJournal(dataDir, archiveID, taskID, explorationID, stage.journal); err != nil {
			return nil, fmt.Errorf("invalid task archive staging journal: %w", err)
		}
		// The journal is written before the first rename, so its presence does not mean
		// the payload is complete: a previous round may have failed mid-loop with a
		// rollback that itself errored, which leaves the root in place. Replay the moves
		// rather than packaging a payload that is missing transcripts or workspace files.
		if err := os.MkdirAll(filepath.Join(stage.payload, "files"), archiveDirMode); err != nil {
			return nil, err
		}
		if err := stage.applyMoves(); err != nil {
			_ = stage.rollback()
			return nil, err
		}
		return stage, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(stage.payload, "files"), archiveDirMode); err != nil {
		return nil, err
	}
	stage.journal = archiveStageJournal{ArchiveID: archiveID, TaskID: taskID}
	targets := []archiveFileMove{}
	taskDir := filepath.Join(dataDir, "tasks", taskID)
	if _, err := os.Lstat(taskDir); err == nil {
		targets = append(targets, archiveFileMove{Source: taskDir, Relative: filepath.Join("files", "tasks", taskID)})
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	transcriptDir := filepath.Join(dataDir, "transcripts")
	entries, err := os.ReadDir(transcriptDir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	prefix := fmt.Sprintf("exp%d-", explorationID)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || (!entry.IsDir() && !strings.HasSuffix(name, ".jsonl")) {
			continue
		}
		targets = append(targets, archiveFileMove{
			Source: filepath.Join(transcriptDir, name), Relative: filepath.Join("files", "transcripts", name),
		})
	}
	// Persist the complete plan before the first rename. Recovery can therefore
	// roll back any prefix of the moves after an abrupt process termination.
	stage.journal.Moves = targets
	if err := writeArchiveJSON(journalPath, stage.journal); err != nil {
		_ = stage.rollback()
		return nil, err
	}
	if err := stage.applyMoves(); err != nil {
		_ = stage.rollback()
		return nil, err
	}
	return stage, nil
}

// archiveRelUnder returns path as a clean name relative to root, refusing
// names that are not strictly beneath root.
func archiveRelUnder(root, path string) (string, error) {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return "", err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %s escapes %s", path, root)
	}
	return rel, nil
}

func (s *taskArchiveFileStage) resolveApplyContext() (string, error) {
	if dataDir := s.resolvedDataDir(); dataDir != "" {
		if err := validateArchiveStageJournal(dataDir, 0, "", 0, s.journal); err != nil {
			return "", fmt.Errorf("invalid task archive staging journal: %w", err)
		}
		return dataDir, nil
	}
	if s.journal.ArchiveID > 0 || s.journal.TaskID != "" || strings.TrimSpace(s.root) == "" {
		return "", errors.New("invalid task archive staging journal: missing data directory")
	}
	dataDir := filepath.Dir(filepath.Clean(s.root))
	if dataDir == "" || dataDir == "." || dataDir == string(filepath.Separator) {
		return "", errors.New("invalid task archive staging journal: invalid root parent")
	}
	for _, move := range s.journal.Moves {
		if move.Relative == "" || filepath.IsAbs(move.Relative) || hasTraversalSegment(move.Relative) {
			return "", fmt.Errorf("invalid task archive relative path %q", move.Relative)
		}
		if move.Source == "" || hasTraversalSegment(move.Source) {
			return "", fmt.Errorf("invalid task archive source path %q", move.Source)
		}
	}
	return dataDir, nil
}

// applyMoves performs the renames recorded in the journal through
// os.OpenRoot(dataDir) so a symlink swapped in after validation cannot move
// data outside dataDir. Entries already sitting in the payload are skipped so an
// interrupted staging round can resume in place; missing sources fail closed.
func (s *taskArchiveFileStage) applyMoves() error {
	dataDir, err := s.resolveApplyContext()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, move := range s.journal.Moves {
		destination := filepath.Join(s.payload, move.Relative)
		destinationRel, err := archiveRelUnder(dataDir, destination)
		if err != nil {
			return err
		}
		if _, err := root.Lstat(destinationRel); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		sourceRel, err := archiveRelUnder(dataDir, move.Source)
		if err != nil {
			return err
		}
		if _, err := root.Lstat(sourceRel); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				// A journal entry is the complete archive plan. Silently omitting a
				// planned path would produce a successful but incomplete archive.
				return fmt.Errorf("archive source %s disappeared: %w", move.Source, fs.ErrNotExist)
			}
			return err
		}
		if parent := filepath.Dir(destinationRel); parent != "." {
			if err := root.MkdirAll(parent, archiveDirMode); err != nil {
				return err
			}
		}
		if err := root.Rename(sourceRel, destinationRel); err != nil {
			return fmt.Errorf("stage task archive path %s: %w", move.Source, err)
		}
	}
	return nil
}

func (s *taskArchiveFileStage) rollback() error {
	if s == nil || s.done {
		return nil
	}
	dataDir, err := s.resolveApplyContext()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	var errs []error
	for i := len(s.journal.Moves) - 1; i >= 0; i-- {
		move := s.journal.Moves[i]
		staged := filepath.Join(s.payload, move.Relative)
		stagedRel, err := archiveRelUnder(dataDir, staged)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if _, err := root.Lstat(stagedRel); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			errs = append(errs, err)
			continue
		}
		sourceRel, err := archiveRelUnder(dataDir, move.Source)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if _, err := root.Lstat(sourceRel); err == nil {
			errs = append(errs, fmt.Errorf("archive rollback destination exists: %s", move.Source))
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		if parent := filepath.Dir(sourceRel); parent != "." {
			if err := root.MkdirAll(parent, 0o755); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if err := root.Rename(stagedRel, sourceRel); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		if err := os.RemoveAll(s.root); err != nil {
			errs = append(errs, err)
		}
	}
	s.done = true
	return errors.Join(errs...)
}

func (s *taskArchiveFileStage) commit() error {
	if s == nil || s.done {
		return nil
	}
	s.done = true
	return os.RemoveAll(s.root)
}

func (move restoredArchivePath) relativeTo(root string) (restoredArchivePath, error) {
	src, err := archiveRelUnder(root, move.Source)
	if err != nil {
		return restoredArchivePath{}, err
	}
	dst, err := archiveRelUnder(root, move.Destination)
	return restoredArchivePath{Source: src, Destination: dst}, err
}

func installTaskArchiveFiles(dataDir, extractedDir, taskID string, archiveID int64) (*taskArchiveRestoreFiles, error) {
	stage := &taskArchiveRestoreFiles{dataDir: dataDir, extracted: extractedDir}
	numericTaskID, err := strconv.ParseInt(taskID, 10, 64)
	if err != nil || numericTaskID <= 0 {
		return nil, fmt.Errorf("invalid restore task id %q", taskID)
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	extractedRel, err := archiveRelUnder(dataDir, extractedDir)
	if err != nil {
		return nil, err
	}
	extraction, err := root.OpenRoot(extractedRel)
	if err != nil {
		return nil, err
	}
	defer extraction.Close()
	sources := []restoredArchivePath{}
	workspace := filepath.Join("files", "tasks", taskID)
	if _, err := extraction.Lstat(workspace); err == nil {
		sources = append(sources, restoredArchivePath{Source: filepath.Join(extractedDir, workspace), Destination: filepath.Join(dataDir, "tasks", taskID)})
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	transcripts := filepath.Join(extractedDir, "files", "transcripts")
	entries, err := fs.ReadDir(extraction.FS(), "files/transcripts")
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, entry := range entries {
		sources = append(sources, restoredArchivePath{
			Source: filepath.Join(transcripts, entry.Name()), Destination: filepath.Join(dataDir, "transcripts", entry.Name()),
		})
	}
	relativeMoves := make([]restoredArchivePath, 0, len(sources))
	for _, source := range sources {
		move, err := source.relativeTo(dataDir)
		if err != nil {
			return nil, err
		}
		relativeMoves = append(relativeMoves, move)
		if _, err := root.Lstat(move.Destination); err == nil {
			return nil, fmt.Errorf("restore destination already exists: %s", move.Destination)
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	stage.moves = sources
	journal := archiveRestoreJournal{ArchiveID: archiveID, TaskID: numericTaskID, Moves: sources}
	if err := writeRootArchiveJSON(extraction, "restore-journal.json", journal); err != nil {
		return nil, err
	}
	for _, move := range relativeMoves {
		if err := root.MkdirAll(filepath.Dir(move.Destination), 0o755); err != nil {
			return nil, errors.Join(err, stage.rollback())
		}
		if err := root.Rename(move.Source, move.Destination); err != nil {
			return nil, errors.Join(err, stage.rollback())
		}
	}
	return stage, nil
}

func (s *taskArchiveRestoreFiles) rollback() error {
	if s == nil || s.done {
		return nil
	}
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	var errs []error
	for i := len(s.moves) - 1; i >= 0; i-- {
		move, err := s.moves[i].relativeTo(s.dataDir)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if _, err := root.Lstat(move.Destination); os.IsNotExist(err) {
			continue
		} else if err != nil {
			errs = append(errs, err)
			continue
		}
		if _, err := root.Lstat(move.Source); err == nil {
			errs = append(errs, fmt.Errorf("restore rollback source exists: %s", move.Source))
			continue
		} else if !os.IsNotExist(err) {
			errs = append(errs, err)
			continue
		}
		if err := root.MkdirAll(filepath.Dir(move.Source), archiveDirMode); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := root.Rename(move.Destination, move.Source); err != nil {
			errs = append(errs, err)
		}
	}
	s.done = len(errs) == 0
	return errors.Join(errs...)
}

func (s *taskArchiveRestoreFiles) commit() error {
	if s == nil || s.done {
		return nil
	}
	s.done = true
	return os.RemoveAll(s.extracted)
}

// recoverTaskArchiveRestoreStages resolves file installs left by an interrupted
// restore. If PostgreSQL committed, installed files are authoritative and only
// the extraction directory is stale. Otherwise all completed renames are moved
// back so the persistent restore job can retry from a clean destination.
func recoverTaskArchiveRestoreStages(dataDir string, pg *pgdb.DB) error {
	parent := filepath.Join(taskArchiveRoot(dataDir), ".restore")
	entries, err := os.ReadDir(parent)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		root := filepath.Join(parent, entry.Name())
		raw, err := os.ReadFile(filepath.Join(root, "restore-journal.json"))
		if os.IsNotExist(err) {
			// Extraction was interrupted before any destination rename.
			if err := os.RemoveAll(root); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var journal archiveRestoreJournal
		if err := json.Unmarshal(raw, &journal); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := validateArchiveRestoreJournal(dataDir, root, journal); err != nil {
			errs = append(errs, fmt.Errorf("invalid task archive restore journal in %s: %w", entry.Name(), err))
			continue
		}
		restored, err := pg.IsTaskArchiveRestored(journal.ArchiveID)
		if errors.Is(err, pgdb.ErrTaskArchiveNotFound) && journal.TaskID > 0 {
			task, taskErr := pg.GetTask(journal.TaskID)
			if taskErr != nil {
				errs = append(errs, taskErr)
				continue
			}
			restored = task != nil
			err = nil
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if restored {
			if err := os.RemoveAll(root); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		stage := &taskArchiveRestoreFiles{dataDir: dataDir, extracted: root, moves: journal.Moves}
		if err := stage.rollback(); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := os.RemoveAll(root); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// recoverTaskArchiveStages resolves file renames left by an interrupted archive.
// A committed cold task already has a verified package, so stale staging can be
// discarded; otherwise files are moved back before the persistent job retries.
func recoverTaskArchiveStages(dataDir string, pg *pgdb.DB) error {
	parent := filepath.Join(taskArchiveRoot(dataDir), ".staging")
	entries, err := os.ReadDir(parent)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		root := filepath.Join(parent, entry.Name())
		raw, err := os.ReadFile(filepath.Join(root, "journal.json"))
		if os.IsNotExist(err) {
			// Either staging died between creating the directory tree and writing the
			// journal — no rename had run, so payload holds nothing — or commit/rollback
			// failed part-way through removing the root, in which case payload only holds
			// copies already inside the package. Without a journal there is nothing to
			// roll back, and reporting an error here keeps the archive worker from ever
			// starting, so discard the directory instead.
			if err := os.RemoveAll(root); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		dirArchiveID, idErr := strconv.ParseInt(entry.Name(), 10, 64)
		if idErr != nil || dirArchiveID <= 0 {
			errs = append(errs, fmt.Errorf("invalid archive staging directory name %q", entry.Name()))
			continue
		}
		var journal archiveStageJournal
		if err := json.Unmarshal(raw, &journal); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := validateArchiveStageJournal(dataDir, dirArchiveID, "", 0, journal); err != nil {
			errs = append(errs, fmt.Errorf("invalid task archive staging journal in %s: %w", entry.Name(), err))
			continue
		}
		archive, getErr := pg.GetTaskArchive(journal.ArchiveID)
		if getErr != nil {
			errs = append(errs, getErr)
			continue
		}
		if archive != nil {
			if expectedTID := strconv.FormatInt(archive.TaskID, 10); expectedTID != journal.TaskID {
				errs = append(errs, fmt.Errorf("staging journal task_id %q does not match archive task_id %q", journal.TaskID, expectedTID))
				continue
			}
		}
		if archive != nil && archive.State == pgdb.ArchiveReady {
			if err := os.RemoveAll(root); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		stage := &taskArchiveFileStage{dataDir: dataDir, root: root, payload: filepath.Join(root, "payload"), journal: journal}
		if err := stage.rollback(); err != nil {
			errs = append(errs, err)
		}
		if archive != nil && archive.ArchivePath != "" {
			_ = os.Remove(archive.ArchivePath)
		}
	}
	return errors.Join(errs...)
}

func recoverTaskArchiveDeletePackages(dataDir string, pg *pgdb.DB) error {
	root := taskArchiveRoot(dataDir)
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		marker := strings.LastIndex(name, ".deleting-")
		if marker < 0 {
			continue
		}
		archiveID, err := strconv.ParseInt(name[marker+len(".deleting-"):], 10, 64)
		if err != nil || archiveID <= 0 {
			continue
		}
		staged := filepath.Join(root, name)
		original := filepath.Join(root, name[:marker])
		archive, err := pg.GetTaskArchive(archiveID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if archive == nil {
			if err := os.Remove(staged); err != nil && !os.IsNotExist(err) {
				errs = append(errs, err)
			}
			continue
		}
		if archive.State == pgdb.DeleteQueued || archive.State == pgdb.Deleting || archive.State == pgdb.DeleteFailed {
			// The idempotent delete worker consumes the staged path directly.
			continue
		}
		if _, err := os.Lstat(original); err == nil {
			errs = append(errs, fmt.Errorf("archive delete recovery destination exists: %s", original))
			continue
		} else if !os.IsNotExist(err) {
			errs = append(errs, err)
			continue
		}
		if err := os.Rename(staged, original); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func stageTaskArchivePackageDelete(archivePath string, archiveID int64) (string, bool, error) {
	staged := archivePath + fmt.Sprintf(".deleting-%d", archiveID)
	if _, err := os.Lstat(staged); err == nil {
		if _, originalErr := os.Lstat(archivePath); originalErr == nil {
			return staged, false, errors.New("归档包原文件和删除暂存文件同时存在")
		} else if !os.IsNotExist(originalErr) {
			return staged, false, originalErr
		}
		return staged, true, nil
	} else if !os.IsNotExist(err) {
		return staged, false, err
	}
	if err := os.Rename(archivePath, staged); err == nil {
		return staged, true, nil
	} else if !os.IsNotExist(err) {
		return staged, false, err
	}
	return staged, false, nil
}

func writeTaskArchivePackage(path, payloadDir string, snapshot *pgdb.TaskArchiveSnapshot) (originalSize, compressedSize int64, checksum string, err error) {
	if snapshot == nil {
		return 0, 0, "", errors.New("nil task archive snapshot")
	}
	if err = os.MkdirAll(filepath.Dir(path), archiveDirMode); err != nil {
		return 0, 0, "", err
	}
	if err := writeArchiveJSON(filepath.Join(payloadDir, "manifest.json"), snapshot); err != nil {
		return 0, 0, "", err
	}
	temporary := path + ".partial"
	_ = os.Remove(temporary)
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, archiveFileMode)
	if err != nil {
		return 0, 0, "", err
	}
	committed := false
	defer func() {
		_ = file.Close()
		if !committed {
			_ = os.Remove(temporary)
		}
	}()
	hasher := sha256.New()
	multi := io.MultiWriter(file, hasher)
	encoder, err := zstd.NewWriter(multi,
		zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(10)),
		zstd.WithEncoderCRC(true),
	)
	if err != nil {
		return 0, 0, "", err
	}
	// Walk and open through an os.Root anchored at payloadDir so directory-to-symlink
	// swaps inside the staged run tree cannot escape payloadDir, and verify each opened
	// handle is still the regular file observed during the walk.
	root, err := os.OpenRoot(payloadDir)
	if err != nil {
		return 0, 0, "", err
	}
	defer root.Close()
	tarWriter := tar.NewWriter(encoder)
	walkErr := walkTaskArchiveRoot(root, ".", func(relative string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if relative == "." || strings.HasPrefix(relative, archiveJSONTempPrefix) {
			return nil
		}
		current := filepath.Join(payloadDir, filepath.FromSlash(relative))
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			// 归档格式端到端只支持普通文件与目录（解包端对其它类型直接报错），
			// 无法还原符号链接。跳过而非整包失败：不读取链接目标(lstat，不越出目录树)，
			// 也不写入 symlink 条目；链接指向树内时目标文件本身仍会被单独遍历归档。
			log.Printf("[task-archive] 跳过符号链接（归档不支持，不影响其它文件）：%s", current)
			return nil
		}
		if !info.Mode().IsRegular() && !info.IsDir() {
			// The restore path supports only regular files and directories. In
			// particular, opening an unattended FIFO here would block the queue.
			log.Printf("[task-archive] 跳过不支持的文件类型 %s：%s", info.Mode().Type(), current)
			return nil
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = relative
		if err := tarWriter.WriteHeader(header); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		originalSize += info.Size()
		if taskArchiveBeforeOpenHook != nil {
			taskArchiveBeforeOpenHook(relative)
		}
		input, err := root.Open(filepath.FromSlash(relative))
		if err != nil {
			return err
		}
		opened, err := input.Stat()
		if err == nil && (!opened.Mode().IsRegular() || !os.SameFile(info, opened)) {
			err = fmt.Errorf("task archive entry %s changed while it was packed", relative)
		}
		if err != nil {
			_ = input.Close()
			return err
		}
		_, copyErr := io.Copy(tarWriter, input)
		closeErr := input.Close()
		return errors.Join(copyErr, closeErr)
	})
	if walkErr != nil {
		_ = tarWriter.Close()
		_ = encoder.Close()
		return 0, 0, "", walkErr
	}
	if err := tarWriter.Close(); err != nil {
		_ = encoder.Close()
		return 0, 0, "", err
	}
	if err := encoder.Close(); err != nil {
		return 0, 0, "", err
	}
	if err := file.Sync(); err != nil {
		return 0, 0, "", err
	}
	if err := file.Close(); err != nil {
		return 0, 0, "", err
	}
	stat, err := os.Stat(temporary)
	if err != nil {
		return 0, 0, "", err
	}
	compressedSize = stat.Size()
	checksum = hex.EncodeToString(hasher.Sum(nil))
	if err := os.Rename(temporary, path); err != nil {
		return 0, 0, "", err
	}
	if err := os.Chmod(path, archiveFileMode); err != nil {
		return 0, 0, "", err
	}
	committed = true
	return originalSize, compressedSize, checksum, nil
}

// walkTaskArchiveRoot walks dir inside root like fs.WalkDir, in lexical order, with
// slash-separated names. It avoids root.FS(), which rejects non-UTF-8 filenames, and
// reads entries from a handle opened inside root so FileInfo never leaves the root.
func walkTaskArchiveRoot(root *os.Root, dir string, fn fs.WalkDirFunc) error {
	handle, err := root.Open(filepath.FromSlash(dir))
	if err != nil {
		return fn(dir, nil, err)
	}
	entries, err := handle.ReadDir(-1)
	_ = handle.Close()
	if err != nil {
		return fn(dir, nil, err)
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		name := entry.Name()
		if dir != "." {
			name = dir + "/" + name
		}
		if err := fn(name, entry, nil); err != nil {
			return err
		}
		if entry.IsDir() {
			if err := walkTaskArchiveRoot(root, name, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

func extractTaskArchivePackage(path, expectedSHA, destination string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	if expectedSHA != "" {
		hasher := sha256.New()
		if _, err := io.Copy(hasher, file); err != nil {
			return err
		}
		if hex.EncodeToString(hasher.Sum(nil)) != strings.ToLower(expectedSHA) {
			return errors.New("task archive checksum mismatch")
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	decoder, err := zstd.NewReader(file)
	if err != nil {
		return err
	}
	defer decoder.Close()
	tarReader := tar.NewReader(decoder)
	if err := os.MkdirAll(destination, archiveDirMode); err != nil {
		return err
	}
	root, err := os.OpenRoot(destination)
	if err != nil {
		return err
	}
	defer root.Close()
	var entries int
	var total int64
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		entries++
		if entries > maxArchiveFiles || header.Size < 0 || total+header.Size > maxArchiveBytes {
			return errors.New("task archive exceeds extraction safety limits")
		}
		total += header.Size
		clean := filepath.Clean(filepath.FromSlash(header.Name))
		if clean == "." || !filepath.IsLocal(clean) {
			return fmt.Errorf("unsafe task archive path %q", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(clean, archiveDirMode); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := root.MkdirAll(filepath.Dir(clean), archiveDirMode); err != nil {
				return err
			}
			output, err := root.OpenFile(clean, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fs.FileMode(header.Mode)&0o777)
			if err != nil {
				return err
			}
			_, copyErr := io.CopyN(output, tarReader, header.Size)
			closeErr := output.Close()
			if err := errors.Join(copyErr, closeErr); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported task archive entry type %d", header.Typeflag)
		}
	}
	return nil
}

func hasTraversalSegment(raw string) bool {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return true
	}
	norm := strings.ReplaceAll(raw, "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isValidArchiveTaskID(taskID string) bool {
	if taskID == "" {
		return false
	}
	n, err := strconv.ParseInt(taskID, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == taskID
}

// validateArchiveStageJournal validates a staging journal before any move or
// rollback runs: ArchiveID and TaskID must match, every Relative must sit under
// files/, and every Source must match a server-derived path under dataDir.
func validateArchiveStageJournal(dataDir string, expectedArchiveID int64, expectedTaskID string, expectedExplorationID int64, j archiveStageJournal) error {
	if strings.TrimSpace(dataDir) == "" {
		return errors.New("missing data directory")
	}
	if j.ArchiveID <= 0 {
		return fmt.Errorf("invalid archive_id %d", j.ArchiveID)
	}
	if expectedArchiveID > 0 && j.ArchiveID != expectedArchiveID {
		return fmt.Errorf("archive_id mismatch: got %d, want %d", j.ArchiveID, expectedArchiveID)
	}
	if !isValidArchiveTaskID(j.TaskID) {
		return fmt.Errorf("invalid task_id %q", j.TaskID)
	}
	if expectedTaskID != "" && j.TaskID != expectedTaskID {
		return fmt.Errorf("task_id mismatch: got %q, want %q", j.TaskID, expectedTaskID)
	}

	cleanDataDir := filepath.Clean(dataDir)
	allowedTaskSrc := filepath.Join(cleanDataDir, "tasks", j.TaskID)
	allowedTaskRel := filepath.Join("files", "tasks", j.TaskID)
	transcriptsDir := filepath.Join(cleanDataDir, "transcripts")
	transcriptsRelDir := filepath.Join("files", "transcripts")

	for _, move := range j.Moves {
		if move.Relative == "" || filepath.IsAbs(move.Relative) || strings.HasPrefix(move.Relative, "/") || strings.HasPrefix(move.Relative, "\\") || hasTraversalSegment(move.Relative) {
			return fmt.Errorf("invalid journal relative path %q", move.Relative)
		}
		cleanRel := filepath.Clean(move.Relative)
		if filepath.IsAbs(cleanRel) || cleanRel == "." || cleanRel == ".." || !strings.HasPrefix(filepath.ToSlash(cleanRel), "files/") {
			return fmt.Errorf("journal relative path %q escapes payload/files", move.Relative)
		}
		if move.Source == "" || hasTraversalSegment(move.Source) {
			return fmt.Errorf("invalid journal source path %q", move.Source)
		}
		cleanSrc := filepath.Clean(move.Source)
		switch {
		case cleanSrc == allowedTaskSrc && cleanRel == allowedTaskRel:
			continue
		case filepath.Dir(cleanSrc) == transcriptsDir && filepath.Dir(cleanRel) == transcriptsRelDir:
			name := filepath.Base(cleanSrc)
			if name != filepath.Base(cleanRel) || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") || !strings.HasPrefix(name, "exp") {
				return fmt.Errorf("invalid journal transcript name %q", name)
			}
			if expectedExplorationID > 0 && !strings.HasPrefix(name, fmt.Sprintf("exp%d-", expectedExplorationID)) {
				return fmt.Errorf("journal transcript %q does not belong to exploration %d", name, expectedExplorationID)
			}
			continue
		default:
			return fmt.Errorf("journal move source %q (relative %q) is not a server-derived task archive path", move.Source, move.Relative)
		}
	}
	return nil
}

// validateArchiveRestoreJournal enforces the same server-derived path bounds on
// restore-journal.json before recoverTaskArchiveRestoreStages rolls back moves.
func validateArchiveRestoreJournal(dataDir, extractedRoot string, j archiveRestoreJournal) error {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(extractedRoot) == "" {
		return errors.New("missing restore directory")
	}
	if j.ArchiveID <= 0 || j.TaskID <= 0 {
		return fmt.Errorf("invalid restore journal ids archive=%d task=%d", j.ArchiveID, j.TaskID)
	}
	taskID := strconv.FormatInt(j.TaskID, 10)
	cleanDataDir := filepath.Clean(dataDir)
	cleanExtracted := filepath.Clean(extractedRoot)
	allowedTaskSrc := filepath.Join(cleanExtracted, "files", "tasks", taskID)
	allowedTaskDst := filepath.Join(cleanDataDir, "tasks", taskID)
	transcriptsSrcDir := filepath.Join(cleanExtracted, "files", "transcripts")
	transcriptsDstDir := filepath.Join(cleanDataDir, "transcripts")

	for _, move := range j.Moves {
		if move.Source == "" || move.Destination == "" || hasTraversalSegment(move.Source) || hasTraversalSegment(move.Destination) {
			return fmt.Errorf("invalid restore journal move %+v", move)
		}
		cleanSrc := filepath.Clean(move.Source)
		cleanDst := filepath.Clean(move.Destination)
		switch {
		case cleanSrc == allowedTaskSrc && cleanDst == allowedTaskDst:
			continue
		case filepath.Dir(cleanSrc) == transcriptsSrcDir && filepath.Dir(cleanDst) == transcriptsDstDir:
			name := filepath.Base(cleanSrc)
			if name != filepath.Base(cleanDst) || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") || !strings.HasPrefix(name, "exp") {
				return fmt.Errorf("invalid restore transcript name %q", name)
			}
			continue
		default:
			return fmt.Errorf("restore journal move %q -> %q is not a server-derived path", move.Source, move.Destination)
		}
	}
	return nil
}

func (s *taskArchiveFileStage) resolvedDataDir() string {
	if strings.TrimSpace(s.dataDir) != "" {
		return s.dataDir
	}
	if strings.TrimSpace(s.root) == "" {
		return ""
	}
	// s.root is <dataDir>/archives/tasks/.staging/<archiveID>
	stagingDir := filepath.Dir(filepath.Clean(s.root))
	tasksDir := filepath.Dir(stagingDir)
	archivesDir := filepath.Dir(tasksDir)
	if filepath.Base(stagingDir) == ".staging" && filepath.Base(tasksDir) == "tasks" && filepath.Base(archivesDir) == "archives" {
		return filepath.Dir(archivesDir)
	}
	return ""
}
