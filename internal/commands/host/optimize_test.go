package host

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOptimizePlanIncludesCategoriesAndStorageCleanupEstimate(t *testing.T) {
	skipNonDarwinOptimizeTest(t)
	homeDir := t.TempDir()
	driveRoot := t.TempDir()
	writeCleanupFixture(t, filepath.Join(homeDir, ".npm", "_cacache", "entry"), "npm")
	writeCleanupFixture(t, filepath.Join(driveRoot, "Caches", "npm", "_cacache", "entry"), "external")

	items, err := buildOptimizePlan(optimizeOptions{
		HomeDir:          homeDir,
		TempDir:          t.TempDir(),
		DriveRoot:        driveRoot,
		CommandAvailable: commandAvailableSet("npm", "brew", "tmutil"),
		CommandRunner:    noopCommandRunner,
		PathExists:       pathExists,
	})
	if err != nil {
		t.Fatalf("buildOptimizePlan returned error: %v", err)
	}

	requireOptimizeItem(t, items, "cpu-pressure-report")
	requireOptimizeItem(t, items, "memory-pressure-report")
	requireOptimizeItem(t, items, "gpu-pressure-report")
	storage := requireOptimizeItem(t, items, "safe-cache-cleanup")
	if storage.EstimatedBytes == 0 {
		t.Fatal("safe-cache-cleanup should include a reclaimable estimate")
	}
}

func TestOptimizeApplySelectionHonorsIncludeForNonDefaultActions(t *testing.T) {
	skipNonDarwinOptimizeTest(t)
	items, err := buildOptimizePlan(optimizeOptions{
		HomeDir:          t.TempDir(),
		TempDir:          t.TempDir(),
		CommandAvailable: commandAvailableSet("tmutil"),
		CommandRunner:    noopCommandRunner,
		PathExists:       pathExists,
		CacheCleanup:     nil,
	})
	if err != nil {
		t.Fatalf("buildOptimizePlan returned error: %v", err)
	}
	selected := optimizeApplySelection(items, optimizeOptions{IncludeIDs: []string{"reduce-ui-motion-transparency"}})
	requireOptimizeItem(t, selected, "reduce-ui-motion-transparency")
	requireNoOptimizeItem(t, selected, "memory-pressure-report")
}

func TestOptimizeCategoryFilter(t *testing.T) {
	skipNonDarwinOptimizeTest(t)
	items, err := buildOptimizePlan(optimizeOptions{
		HomeDir:          t.TempDir(),
		TempDir:          t.TempDir(),
		CommandAvailable: commandAvailableSet(),
		CommandRunner:    noopCommandRunner,
		PathExists:       pathExists,
		CacheCleanup:     []hostCleanupOption{},
	})
	if err != nil {
		t.Fatalf("buildOptimizePlan returned error: %v", err)
	}
	filtered := filterOptimizeItems(items, optimizeOptions{Categories: []string{"gpu"}})
	requireOptimizeItem(t, filtered, "gpu-pressure-report")
	requireOptimizeItem(t, filtered, "reduce-ui-motion-transparency")
	requireNoOptimizeItem(t, filtered, "cpu-pressure-report")
}

func TestOptimizeMetadataMarkersStayInGeneratedExternalDirs(t *testing.T) {
	skipNonDarwinOptimizeTest(t)
	driveRoot := t.TempDir()
	for _, dir := range externalGeneratedDirs(driveRoot) {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatalf("mkdir generated dir: %v", err)
		}
	}
	userProject := filepath.Join(driveRoot, "Orgs", "personal", "projects", "my-app")
	if err := os.MkdirAll(userProject, 0755); err != nil {
		t.Fatalf("mkdir user project: %v", err)
	}

	err := applyMetadataNeverIndexMarkers(optimizeOptions{
		DriveRoot:  driveRoot,
		PathExists: pathExists,
	})
	if err != nil {
		t.Fatalf("applyMetadataNeverIndexMarkers returned error: %v", err)
	}
	for _, dir := range externalGeneratedDirs(driveRoot) {
		if _, err := os.Stat(filepath.Join(dir, ".metadata_never_index")); err != nil {
			t.Fatalf("expected marker in %s: %v", dir, err)
		}
	}
	if _, err := os.Stat(filepath.Join(userProject, ".metadata_never_index")); !os.IsNotExist(err) {
		t.Fatalf("did not expect marker in user project, stat err = %v", err)
	}
}

func skipNonDarwinOptimizeTest(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("host optimize is macOS-only")
	}
}

func commandAvailableSet(commands ...string) func(string) bool {
	available := map[string]bool{}
	for _, command := range commands {
		available[command] = true
	}
	return func(command string) bool {
		return available[command]
	}
}

func noopCommandRunner(string, ...string) (string, error) {
	return "", nil
}

func requireOptimizeItem(t *testing.T, items []optimizeItem, id string) optimizeItem {
	t.Helper()
	for _, item := range items {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("expected optimize item %q in %+v", id, optimizeItemIDs(items))
	return optimizeItem{}
}

func requireNoOptimizeItem(t *testing.T, items []optimizeItem, id string) {
	t.Helper()
	for _, item := range items {
		if item.ID == id {
			t.Fatalf("did not expect optimize item %q in %+v", id, optimizeItemIDs(items))
		}
	}
}

func optimizeItemIDs(items []optimizeItem) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}
