package server

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func mustWriteArchiveTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newRootStageFixture(t *testing.T, dataDir string, archiveID int64, taskID string) *taskArchiveFileStage {
	t.Helper()
	root := filepath.Join(taskArchiveRoot(dataDir), ".staging", fmt.Sprintf("%d", archiveID))
	payload := filepath.Join(root, "payload")
	if err := os.MkdirAll(filepath.Join(payload, "files"), archiveDirMode); err != nil {
		t.Fatal(err)
	}
	return &taskArchiveFileStage{
		dataDir: dataDir,
		root:    root,
		payload: payload,
		journal: archiveStageJournal{
			ArchiveID: archiveID,
			TaskID:    taskID,
			Moves: []archiveFileMove{
				{Source: filepath.Join(dataDir, "tasks", taskID), Relative: filepath.Join("files", "tasks", taskID)},
			},
		},
	}
}

func TestTaskArchiveStageMovesRootConfinement(t *testing.T) {
	t.Parallel()

	t.Run("source_parent_symlink_escape_refused", func(t *testing.T) {
		dataDir := t.TempDir()
		outsideDir := t.TempDir()
		victimDir := filepath.Join(outsideDir, "tasks", "7")
		mustWriteArchiveTestFile(t, filepath.Join(victimDir, "victim.txt"), "KEEP_OUTSIDE")
		if err := os.Symlink(filepath.Join(outsideDir, "tasks"), filepath.Join(dataDir, "tasks")); err != nil {
			t.Fatal(err)
		}

		stage := newRootStageFixture(t, dataDir, 51, "7")
		if err := stage.applyMoves(); err == nil {
			t.Fatal("applyMoves moved a source through a symlink escaping the data dir")
		}
		if _, err := os.Stat(filepath.Join(victimDir, "victim.txt")); err != nil {
			t.Fatalf("applyMoves moved data outside the data dir through a symlink: %v", err)
		}
	})

	t.Run("destination_parent_symlink_escape_refused", func(t *testing.T) {
		dataDir := t.TempDir()
		outsideDir := t.TempDir()
		taskDir := filepath.Join(dataDir, "tasks", "7")
		mustWriteArchiveTestFile(t, filepath.Join(taskDir, "ok.txt"), "VALID")
		stage := newRootStageFixture(t, dataDir, 52, "7")
		if err := os.RemoveAll(filepath.Join(stage.payload, "files")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDir, filepath.Join(stage.payload, "files")); err != nil {
			t.Fatal(err)
		}

		if err := stage.applyMoves(); err == nil {
			t.Fatal("applyMoves moved a source to a destination through a symlink escaping the data dir")
		}
		if _, err := os.Stat(filepath.Join(outsideDir, "tasks", "7")); !os.IsNotExist(err) {
			t.Fatalf("applyMoves staged files outside the data dir through a symlink: %v", err)
		}
		if _, err := os.Stat(filepath.Join(taskDir, "ok.txt")); err != nil {
			t.Fatalf("applyMoves moved the source despite the escaping destination: %v", err)
		}
	})

	t.Run("tampered_journal_traversal_refused", func(t *testing.T) {
		dataDir := t.TempDir()
		stage := newRootStageFixture(t, dataDir, 55, "7")
		stage.journal.Moves = []archiveFileMove{
			{Source: filepath.Join(dataDir, "..", "outside"), Relative: "files/tasks/7"},
		}
		if err := stage.applyMoves(); err == nil {
			t.Fatal("applyMoves accepted tampered journal source with traversal")
		}
		if err := validateArchiveRestoreJournal(dataDir, filepath.Join(dataDir, "archives", "tasks", ".restore", "55"), archiveRestoreJournal{
			ArchiveID: 55,
			TaskID:    7,
			Moves:     []restoredArchivePath{{Source: "/etc/passwd", Destination: filepath.Join(dataDir, "tasks", "7")}},
		}); err == nil {
			t.Fatal("validateArchiveRestoreJournal accepted non-derived source")
		}
	})

	t.Run("normal_stage_and_rollback_apply", func(t *testing.T) {
		dataDir := t.TempDir()
		taskDir := filepath.Join(dataDir, "tasks", "7")
		mustWriteArchiveTestFile(t, filepath.Join(taskDir, "ok.txt"), "VALID")
		stage := newRootStageFixture(t, dataDir, 54, "7")

		if err := stage.applyMoves(); err != nil {
			t.Fatalf("applyMoves rejected a normal journal: %v", err)
		}
		stagedFile := filepath.Join(stage.payload, "files", "tasks", "7", "ok.txt")
		if got, err := os.ReadFile(stagedFile); err != nil || string(got) != "VALID" {
			t.Fatalf("staged file mismatch: got=%q err=%v", got, err)
		}
		if _, err := os.Stat(taskDir); !os.IsNotExist(err) {
			t.Fatalf("source directory still present after staging: %v", err)
		}

		if err := stage.rollback(); err != nil {
			t.Fatalf("rollback rejected a normal journal: %v", err)
		}
		if got, err := os.ReadFile(filepath.Join(taskDir, "ok.txt")); err != nil || string(got) != "VALID" {
			t.Fatalf("restored file mismatch: got=%q err=%v", got, err)
		}
		if _, err := os.Stat(stagedFile); !os.IsNotExist(err) {
			t.Fatalf("staged file still present after rollback: %v", err)
		}
	})
}
