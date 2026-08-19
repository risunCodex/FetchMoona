package engine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fixedDiskSpace int64

func (f fixedDiskSpace) GetAvailableSpace(string) (int64, error) { return int64(f), nil }

func TestDiskAdmissionPreservesFloorAfterProjectedTransfer(t *testing.T) {
	root := t.TempDir()
	eng := NewEngine(nil, Config{OutputDir: root}, root)
	eng.SetDiskSpaceChecker(fixedDiskSpace(6 * 1024 * 1024 * 1024))
	err := eng.checkDiskAdmission(root, 5, 1024*1024*1024)
	var pressure *DiskSpaceError
	if !errors.As(err, &pressure) {
		t.Fatalf("error = %v, want DiskSpaceError", err)
	}
	if pressure.RequiredBytes != 7*1024*1024*1024 || pressure.ProjectedBytes != 1024*1024*1024 {
		t.Fatalf("pressure = %#v", pressure)
	}
}

func TestKnownSizeDiskPressureBecomesTypedTerminalTask(t *testing.T) {
	root := t.TempDir()
	eng := NewEngine(nil, Config{OutputDir: root, MinDiskSpaceGB: 5}, root)
	eng.SetDiskSpaceChecker(fixedDiskSpace(6 * 1024 * 1024 * 1024))
	id := "known-size"
	eng.tracker.Register(Task{ID: id, Status: StatusQueued, CreatedAt: time.Now()})
	err := eng.checkDiskAdmission(root, 5, 1024*1024*1024)
	var pressure *DiskSpaceError
	if !errors.As(err, &pressure) {
		t.Fatalf("error = %v, want DiskSpaceError", err)
	}
	eng.tracker.DiskPressure(id, pressure.Error())
	task, ok := eng.GetTask(id)
	if !ok || task.Status != StatusDiskPressure {
		t.Fatalf("task = %#v, %v; want disk_pressure", task, ok)
	}
	if task.Error == "" || !task.Status.IsTerminal() {
		t.Fatal("disk-pressure task omitted terminal typed state")
	}
}

func TestCleanupBatchBoundsEachSweep(t *testing.T) {
	root := t.TempDir()
	eng := NewEngine(nil, Config{OutputDir: root}, root)
	for i := range 5 {
		path := filepath.Join(root, ".dl_"+string(rune('a'+i)))
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatalf("Mkdir: %v", err)
		}
	}
	removed, err := eng.CleanupBatch(2)
	if err != nil || removed != 2 {
		t.Fatalf("CleanupBatch = %d, %v; want 2, nil", removed, err)
	}
	removed, err = eng.CleanupBatch(2)
	if err != nil || removed != 2 {
		t.Fatalf("second CleanupBatch = %d, %v; want 2, nil", removed, err)
	}
}
