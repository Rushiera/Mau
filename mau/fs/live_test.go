package fs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestServiceSetRootsLive 热更新根表——EnableLive 后 SetRoots 立即改读写面与 Base / RecycleRoot。
func TestServiceSetRootsLive(t *testing.T) {
	base := t.TempDir()
	rootA := filepath.Join(base, "a")
	rootB := filepath.Join(base, "b")
	if err := os.MkdirAll(rootA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(rootB, 0o755); err != nil {
		t.Fatal(err)
	}
	svc := &Service{Roots: []Root{{ID: "workspace", Path: rootA, Writable: true}}}
	svc.Base = rootA
	svc.RecycleRoot = filepath.Join(rootA, "tools", "CatTemp", "fs_recycle")
	svc.EnableLive()

	// 更新前：rootB 越界
	if _, err := svc.Resolve(filepath.Join(rootB, "x.txt"), false); err == nil {
		t.Fatal("未加入前应判越界")
	}
	svc.SetRoots([]Root{{ID: "workspace", Path: rootB, Writable: true}})

	got, err := svc.Resolve(filepath.Join(rootB, "x.txt"), false)
	if err != nil || !strings.EqualFold(got, filepath.Join(rootB, "x.txt")) {
		t.Fatalf("热更新后应可解析: got=%q err=%v", got, err)
	}
	if _, err := svc.Resolve(filepath.Join(rootA, "x.txt"), false); err == nil {
		t.Fatal("移除根后应判越界")
	}
	if !strings.EqualFold(svc.BasePath(), rootB) {
		t.Fatalf("Base 未跟随热更新: %q", svc.BasePath())
	}
	wantRecycle := filepath.Join(rootB, "tools", "CatTemp", "fs_recycle")
	if !strings.EqualFold(svc.RecyclePath(), wantRecycle) {
		t.Fatalf("RecycleRoot 未跟随热更新: %q", svc.RecyclePath())
	}
	if roots := svc.RootList(); len(roots) != 1 || !strings.EqualFold(roots[0].Path, rootB) {
		t.Fatalf("RootList 未跟随热更新: %+v", roots)
	}

	// 根 id 寻址同步切到新根
	viaID, err := svc.Resolve("workspace:y.txt", false)
	if err != nil || !strings.EqualFold(viaID, filepath.Join(rootB, "y.txt")) {
		t.Fatalf("根 id 寻址未跟随: got=%q err=%v", viaID, err)
	}
}

// TestRootsSlotReplace RootsSlot 复制语义——Replace 拷贝入参、Snapshot 返回副本。
func TestRootsSlotReplace(t *testing.T) {
	src := []Root{{ID: "a", Path: `D:\a`, Writable: true}}
	slot := NewRootsSlot(src)
	src[0].Path = `D:\mutated`
	if snap := slot.Snapshot(); len(snap) != 1 || snap[0].Path != `D:\a` {
		t.Fatalf("构造应拷贝入参: %+v", snap)
	}
	snap := slot.Snapshot()
	snap[0].Path = `D:\mutated2`
	if got := slot.Snapshot(); got[0].Path != `D:\a` {
		t.Fatalf("Snapshot 应返回副本: %+v", got)
	}
	slot.Replace(nil)
	if got := slot.Snapshot(); len(got) != 0 {
		t.Fatalf("Replace(nil) 后应为空: %+v", got)
	}
	var nilSlot *RootsSlot
	nilSlot.Replace([]Root{{ID: "x"}})
	if nilSlot.Snapshot() != nil {
		t.Fatal("nil 槽应安全返回 nil")
	}
}

// TestWritableOnly 可写根过滤——只留 writable=true 且 path 非空。
func TestWritableOnly(t *testing.T) {
	got := WritableOnly([]Root{
		{ID: "a", Path: `D:\a`, Writable: true},
		{ID: "b", Path: `D:\b`, Writable: false},
		{ID: "c", Path: "", Writable: true},
	})
	if len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("过滤结果不符: %+v", got)
	}
}
