package library

import (
	"bytes"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"uuid"
)

func checkStages(t *testing.T, db *DB, want int) {
	t.Helper()
	var count int
	checkRecovery(t, db.QueryRow("SELECT count(*) FROM epub_stages").Scan(&count))
	if count != want {
		t.Fatalf("staging reservations %d, want %d", count, want)
	}
}

func TestRestartWithAbandonedStages(t *testing.T) {
	ctx := t.Context()
	db, root, id, _ := editableArchive(t, targetPath, "3.0")
	b, err := db.Editable(ctx, id)
	checkRecovery(t, err)
	dir, err := root.OpenRoot("receipt")
	checkRecovery(t, err)
	defer dir.Close()
	// A collision must never create a reservation for an unrelated file.
	untracked := uuid.New()
	checkRecovery(t, dir.WriteFile(stageName(untracked), []byte("keep"), 0600))
	if _, err := db.createStage(ctx, dir, untracked, b.File); !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	partial := uuid.New()
	f, err := db.createStage(ctx, dir, partial, b.File)
	checkRecovery(t, err)
	_, err = f.WriteString("partial")
	checkRecovery(t, err)
	checkRecovery(t, f.Close())
	// A crash before create or just after unlink leaves only the reservation.
	_, err = db.Exec("INSERT INTO epub_stages VALUES(?,?,?)", uuid.New().String(), b.File.ID, b.File.Path)
	checkRecovery(t, err)
	checkStages(t, db, 2)
	checkRecovery(t, db.Close())
	reopened, err := Open(filepath.Join(root.Name(), "library.db"), root.Name())
	checkRecovery(t, err)
	defer reopened.Close()
	checkRecovery(t, reopened.RecoverEPUBEdits(ctx, root))
	checkRecovery(t, reopened.RecoverEPUBEdits(ctx, root))
	checkStages(t, reopened, 0)
	if _, err := dir.Lstat(stageName(partial)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("abandoned file remains", err)
	}
	if data, err := dir.ReadFile(stageName(untracked)); err != nil || string(data) != "keep" {
		t.Fatal("untracked file changed", err)
	}
}

func TestCleanupRefusesUnsafeState(t *testing.T) {
	for _, state := range []string{"changed book", "symlink", "wrong path", "invalid operation"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			db, root, id, _ := editableArchive(t, targetPath, "3.0")
			b, err := db.Editable(ctx, id)
			checkRecovery(t, err)
			dir, err := root.OpenRoot("receipt")
			checkRecovery(t, err)
			defer dir.Close()
			op := uuid.New()
			f, err := db.createStage(ctx, dir, op, b.File)
			checkRecovery(t, err)
			checkRecovery(t, f.Close())
			switch state {
			case "changed book":
				err = root.WriteFile(targetPath, []byte("changed"), 0600)
			case "symlink":
				checkRecovery(t, dir.Remove(stageName(op)))
				err = dir.Symlink("book.epub", stageName(op))
			case "wrong path":
				_, err = db.Exec("UPDATE epub_stages SET relative_path='../wrong.epub'")
			case "invalid operation":
				_, err = db.Exec("UPDATE epub_stages SET operation_id='wrong'")
			}
			checkRecovery(t, err)
			if err := db.RecoverEPUBEdits(ctx, root); err == nil {
				t.Fatal("unsafe cleanup succeeded")
			}
			checkStages(t, db, 1)
			_, err = dir.Lstat(stageName(op))
			checkRecovery(t, err)
		})
	}
}

func TestMigrateV3PendingReplacement(t *testing.T) {
	db, root, _, want := pendingBook(t, targetPath)
	// Version 3 already supported pending replacements.
	_, err := db.Exec("DROP TABLE epub_stages; PRAGMA user_version=3")
	checkRecovery(t, err)
	checkRecovery(t, db.Close())
	reopened, err := Open(filepath.Join(root.Name(), "library.db"), root.Name())
	checkRecovery(t, err)
	defer reopened.Close()
	checkRecovery(t, reopened.RecoverEPUBEdits(t.Context(), root))
	checkStages(t, reopened, 0)
	got, err := root.ReadFile(targetPath)
	checkRecovery(t, err)
	if !bytes.Equal(got, want) {
		t.Fatal("migration lost replacement")
	}
}
