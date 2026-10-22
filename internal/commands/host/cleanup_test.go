package host

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHostCleanupDefaultUsesInstalledToolsOnly(t *testing.T) {
	homeDir := t.TempDir()
	tempDir := t.TempDir()
	writeCleanupFixture(t, filepath.Join(homeDir, ".npm", "_cacache", "entry"), "npm-cache")
	writeCleanupFixture(t, filepath.Join(homeDir, "Library", "Caches", "ms-playwright", "browser"), "playwright-cache")

	options, err := discoverHostCleanupOptions(hostCleanupDiscoveryOptions{
		Scope:        hostCleanupScopeHost,
		HomeDir:      homeDir,
		TempDir:      tempDir,
		Definitions:  defaultHostCleanupDefinitions(),
		PathExists:   pathExists,
		DriveRoot:    "",
		IncludeIDs:   nil,
		ExcludeIDs:   nil,
		DeepAnalysis: false,
		CommandAvailable: func(command string) bool {
			return command == "npm"
		},
	})
	if err != nil {
		t.Fatalf("discoverHostCleanupOptions returned error: %v", err)
	}

	requireCleanupOption(t, options, "npm-cache")
	requireNoCleanupOption(t, options, "playwright-cache")
}

func TestHostCleanupDeepAnalysisFindsLeftoversWithoutInstalledApp(t *testing.T) {
	homeDir := t.TempDir()
	tempDir := t.TempDir()
	writeCleanupFixture(t, filepath.Join(homeDir, "Library", "Caches", "ms-playwright", "browser"), "playwright-cache")

	defaultOptions, err := discoverHostCleanupOptions(hostCleanupDiscoveryOptions{
		Scope:            hostCleanupScopeHost,
		HomeDir:          homeDir,
		TempDir:          tempDir,
		Definitions:      defaultHostCleanupDefinitions(),
		PathExists:       pathExists,
		CommandAvailable: func(string) bool { return false },
	})
	if err != nil {
		t.Fatalf("default discovery returned error: %v", err)
	}
	requireNoCleanupOption(t, defaultOptions, "playwright-cache")

	deepOptions, err := discoverHostCleanupOptions(hostCleanupDiscoveryOptions{
		Scope:            hostCleanupScopeHost,
		HomeDir:          homeDir,
		TempDir:          tempDir,
		Definitions:      defaultHostCleanupDefinitions(),
		PathExists:       pathExists,
		CommandAvailable: func(string) bool { return false },
		DeepAnalysis:     true,
	})
	if err != nil {
		t.Fatalf("deep discovery returned error: %v", err)
	}
	requireCleanupOption(t, deepOptions, "playwright-cache")
}

func TestHostCleanupBrowserAndGhosttyTargetsUseInstalledBundleIDs(t *testing.T) {
	homeDir := t.TempDir()
	tempDir := t.TempDir()
	chromePath := filepath.Join(homeDir, "Library", "Caches", "Google", "Chrome", "entry")
	ghosttyPath := filepath.Join(homeDir, "Library", "Caches", "com.mitchellh.ghostty", "entry")
	ghosttyLogPath := filepath.Join(homeDir, "Library", "Logs", "Ghostty", "ghostty.log")
	writeCleanupFixture(t, chromePath, "chrome")
	writeCleanupFixture(t, ghosttyPath, "ghostty")
	writeCleanupFixture(t, ghosttyLogPath, "log")

	options, err := discoverHostCleanupOptions(hostCleanupDiscoveryOptions{
		Scope:              hostCleanupScopeHost,
		HomeDir:            homeDir,
		TempDir:            tempDir,
		Definitions:        defaultHostCleanupDefinitions(),
		PathExists:         pathExists,
		CommandAvailable:   func(string) bool { return false },
		InstalledBundleIDs: []string{"com.google.Chrome", "com.mitchellh.ghostty"},
		ApplicationRoots:   []string{filepath.Join(homeDir, "Applications")},
	})
	if err != nil {
		t.Fatalf("discoverHostCleanupOptions returned error: %v", err)
	}
	chrome := requireCleanupOption(t, options, "chrome-browser-cache")
	requireCleanupOptionPath(t, chrome, filepath.Dir(chromePath))
	ghostty := requireCleanupOption(t, options, "ghostty-cache")
	requireCleanupOptionPath(t, ghostty, filepath.Dir(ghosttyPath))
	ghosttyLogs := requireCleanupOption(t, options, "ghostty-logs")
	requireCleanupOptionPath(t, ghosttyLogs, filepath.Dir(ghosttyLogPath))
}

func TestHostCleanupDeepAnalysisFindsOrphanedAppleCachesAndLogs(t *testing.T) {
	homeDir := t.TempDir()
	tempDir := t.TempDir()
	orphanedCache := filepath.Join(homeDir, "Library", "Caches", "com.example.Removed", "entry")
	installedCache := filepath.Join(homeDir, "Library", "Caches", "com.example.Installed", "entry")
	appleCache := filepath.Join(homeDir, "Library", "Caches", "com.apple.SafeToSkip", "entry")
	orphanedSavedState := filepath.Join(homeDir, "Library", "Saved Application State", "com.example.Removed.savedState", "state")
	writeCleanupFixture(t, orphanedCache, "orphaned")
	writeCleanupFixture(t, installedCache, "installed")
	writeCleanupFixture(t, appleCache, "apple")
	writeCleanupFixture(t, orphanedSavedState, "state")
	writeCleanupFixture(t, filepath.Join(homeDir, "Library", "Caches", "PlainName", "entry"), "plain")

	defaultOptions, err := discoverHostCleanupOptions(hostCleanupDiscoveryOptions{
		Scope:              hostCleanupScopeHost,
		HomeDir:            homeDir,
		TempDir:            tempDir,
		Definitions:        defaultHostCleanupDefinitions(),
		PathExists:         pathExists,
		CommandAvailable:   func(string) bool { return false },
		InstalledBundleIDs: []string{"com.example.Installed"},
		ApplicationRoots:   []string{filepath.Join(homeDir, "Applications")},
	})
	if err != nil {
		t.Fatalf("default discovery returned error: %v", err)
	}
	requireNoCleanupOption(t, defaultOptions, "orphaned-apple-app-caches")

	deepOptions, err := discoverHostCleanupOptions(hostCleanupDiscoveryOptions{
		Scope:              hostCleanupScopeHost,
		HomeDir:            homeDir,
		TempDir:            tempDir,
		Definitions:        defaultHostCleanupDefinitions(),
		PathExists:         pathExists,
		CommandAvailable:   func(string) bool { return false },
		DeepAnalysis:       true,
		InstalledBundleIDs: []string{"com.example.Installed"},
		ApplicationRoots:   []string{filepath.Join(homeDir, "Applications")},
	})
	if err != nil {
		t.Fatalf("deep discovery returned error: %v", err)
	}
	orphanedCaches := requireCleanupOption(t, deepOptions, "orphaned-apple-app-caches")
	requireCleanupOptionPath(t, orphanedCaches, filepath.Dir(orphanedCache))
	requireNoCleanupOptionPath(t, orphanedCaches, filepath.Dir(installedCache))
	requireNoCleanupOptionPath(t, orphanedCaches, filepath.Dir(appleCache))
	requireNoCleanupOptionPath(t, orphanedCaches, filepath.Join(homeDir, "Library", "Caches", "PlainName"))

	orphanedLogs := requireCleanupOption(t, deepOptions, "orphaned-apple-app-logs")
	requireCleanupOptionPath(t, orphanedLogs, filepath.Dir(orphanedSavedState))
}

func TestHostCleanupExternalScopeOnlyReturnsDriveTargets(t *testing.T) {
	homeDir := t.TempDir()
	tempDir := t.TempDir()
	driveRoot := t.TempDir()
	writeCleanupFixture(t, filepath.Join(homeDir, ".npm", "_cacache", "entry"), "host")
	writeCleanupFixture(t, filepath.Join(driveRoot, "Caches", "npm", "_cacache", "entry"), "external")

	options, err := discoverHostCleanupOptions(hostCleanupDiscoveryOptions{
		Scope:            hostCleanupScopeExternal,
		HomeDir:          homeDir,
		TempDir:          tempDir,
		DriveRoot:        driveRoot,
		Definitions:      defaultHostCleanupDefinitions(),
		PathExists:       pathExists,
		CommandAvailable: func(command string) bool { return command == "npm" },
	})
	if err != nil {
		t.Fatalf("discoverHostCleanupOptions returned error: %v", err)
	}

	requireCleanupOption(t, options, "external-npm-cache")
	requireNoCleanupOption(t, options, "npm-cache")
}

func TestHostCleanupIncludeExcludeAndCategoryFilters(t *testing.T) {
	homeDir := t.TempDir()
	tempDir := t.TempDir()
	writeCleanupFixture(t, filepath.Join(homeDir, ".m2", "repository", "artifact"), "maven")
	writeCleanupFixture(t, filepath.Join(homeDir, ".npm", "_cacache", "entry"), "npm")

	options, err := discoverHostCleanupOptions(hostCleanupDiscoveryOptions{
		Scope:            hostCleanupScopeHost,
		HomeDir:          homeDir,
		TempDir:          tempDir,
		Definitions:      defaultHostCleanupDefinitions(),
		PathExists:       pathExists,
		CommandAvailable: func(command string) bool { return command == "npm" },
		IncludeIDs:       []string{"maven-repository-cache"},
		ExcludeIDs:       []string{"npm-cache"},
		Categories:       []string{"cache"},
	})
	if err != nil {
		t.Fatalf("discoverHostCleanupOptions returned error: %v", err)
	}

	requireCleanupOption(t, options, "maven-repository-cache")
	requireNoCleanupOption(t, options, "npm-cache")
}

func TestHostCleanupSkipsUnsafePathsAndSymlinks(t *testing.T) {
	homeDir := t.TempDir()
	tempDir := t.TempDir()
	outsideDir := t.TempDir()
	writeCleanupFixture(t, filepath.Join(outsideDir, "cache", "entry"), "outside")

	if err := os.Symlink(outsideDir, filepath.Join(homeDir, ".npm")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	options, err := discoverHostCleanupOptions(hostCleanupDiscoveryOptions{
		Scope:            hostCleanupScopeHost,
		HomeDir:          homeDir,
		TempDir:          tempDir,
		Definitions:      defaultHostCleanupDefinitions(),
		PathExists:       pathExists,
		CommandAvailable: func(command string) bool { return command == "npm" },
	})
	if err != nil {
		t.Fatalf("discoverHostCleanupOptions returned error: %v", err)
	}
	requireNoCleanupOption(t, options, "npm-cache")

	unsafeOptions, err := discoverHostCleanupOptions(hostCleanupDiscoveryOptions{
		Scope:            hostCleanupScopeHost,
		HomeDir:          homeDir,
		TempDir:          tempDir,
		Definitions:      []hostCleanupDefinition{{ID: "unsafe", Name: "Unsafe", Scope: hostCleanupScopeHost, Category: "cache", Default: true, IncludeIfExists: true, Paths: []string{filepath.Join(outsideDir, "cache")}}},
		PathExists:       pathExists,
		CommandAvailable: func(string) bool { return false },
	})
	if err != nil {
		t.Fatalf("unsafe discovery returned error: %v", err)
	}
	if len(unsafeOptions) != 0 {
		t.Fatalf("unsafe path should be skipped, got %+v", unsafeOptions)
	}

	escapeHome := t.TempDir()
	escapeTarget := t.TempDir()
	if err := os.MkdirAll(filepath.Join(escapeHome, "Library"), 0755); err != nil {
		t.Fatalf("mkdir escaped home library: %v", err)
	}
	if err := os.Symlink(escapeTarget, filepath.Join(escapeHome, "Library", "Caches")); err != nil {
		t.Fatalf("create parent symlink: %v", err)
	}
	writeCleanupFixture(t, filepath.Join(escapeTarget, "Yarn", "entry"), "escaped")

	escapedOptions, err := discoverHostCleanupOptions(hostCleanupDiscoveryOptions{
		Scope:            hostCleanupScopeHost,
		HomeDir:          escapeHome,
		TempDir:          tempDir,
		Definitions:      defaultHostCleanupDefinitions(),
		PathExists:       pathExists,
		CommandAvailable: func(command string) bool { return command == "yarn" },
	})
	if err != nil {
		t.Fatalf("escaped discovery returned error: %v", err)
	}
	requireNoCleanupOption(t, escapedOptions, "yarn-cache")
}

func TestDeleteHostCleanupOptionsRemovesTargetsAndReportsSize(t *testing.T) {
	homeDir := t.TempDir()
	tempDir := t.TempDir()
	cachePath := filepath.Join(homeDir, ".npm", "_cacache", "entry")
	writeCleanupFixture(t, cachePath, "1234567890")

	options, err := discoverHostCleanupOptions(hostCleanupDiscoveryOptions{
		Scope:            hostCleanupScopeHost,
		HomeDir:          homeDir,
		TempDir:          tempDir,
		Definitions:      defaultHostCleanupDefinitions(),
		PathExists:       pathExists,
		CommandAvailable: func(command string) bool { return command == "npm" },
	})
	if err != nil {
		t.Fatalf("discoverHostCleanupOptions returned error: %v", err)
	}
	if err := deleteHostCleanupOptions(options, hostCleanupDiscoveryOptions{
		Scope:      hostCleanupScopeHost,
		HomeDir:    homeDir,
		TempDir:    tempDir,
		PathExists: pathExists,
	}); err != nil {
		t.Fatalf("deleteHostCleanupOptions returned error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(homeDir, ".npm")); !os.IsNotExist(err) {
		t.Fatalf("expected npm cache to be removed, stat err = %v", err)
	}
}

func writeCleanupFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir fixture: %v", err)
	}
	if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func requireCleanupOption(t *testing.T, options []hostCleanupOption, id string) hostCleanupOption {
	t.Helper()
	for _, option := range options {
		if option.ID == id {
			return option
		}
	}
	t.Fatalf("expected cleanup option %q in %+v", id, cleanupOptionIDs(options))
	return hostCleanupOption{}
}

func requireNoCleanupOption(t *testing.T, options []hostCleanupOption, id string) {
	t.Helper()
	for _, option := range options {
		if option.ID == id {
			t.Fatalf("did not expect cleanup option %q in %+v", id, cleanupOptionIDs(options))
		}
	}
}

func requireCleanupOptionPath(t *testing.T, option hostCleanupOption, path string) {
	t.Helper()
	for _, item := range option.Items {
		if filepath.Clean(item.Path) == filepath.Clean(path) {
			return
		}
	}
	t.Fatalf("expected cleanup option %q to include %s, got %+v", option.ID, path, cleanupOptionPaths(option))
}

func requireNoCleanupOptionPath(t *testing.T, option hostCleanupOption, path string) {
	t.Helper()
	for _, item := range option.Items {
		if filepath.Clean(item.Path) == filepath.Clean(path) {
			t.Fatalf("did not expect cleanup option %q to include %s, got %+v", option.ID, path, cleanupOptionPaths(option))
		}
	}
}

func cleanupOptionPaths(option hostCleanupOption) []string {
	paths := make([]string, 0, len(option.Items))
	for _, item := range option.Items {
		paths = append(paths, item.Path)
	}
	return paths
}

func cleanupOptionIDs(options []hostCleanupOption) []string {
	ids := make([]string, 0, len(options))
	for _, option := range options {
		ids = append(ids, option.ID)
	}
	return ids
}
