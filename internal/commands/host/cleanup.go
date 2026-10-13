package host

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/callum-baillie/drive-agent/internal/filesystem"
	"github.com/callum-baillie/drive-agent/internal/shell"
	"github.com/callum-baillie/drive-agent/internal/ui"
	"github.com/callum-baillie/drive-agent/internal/utils"
)

const (
	hostCleanupScopeAll      = "all"
	hostCleanupScopeHost     = "host"
	hostCleanupScopeExternal = "external"
)

type hostCleanupMode int

const (
	hostCleanupModeDefault hostCleanupMode = iota
	hostCleanupModeScan
	hostCleanupModeApply
	hostCleanupModeInteractive
)

type hostCleanupDefinition struct {
	ID              string
	Name            string
	Description     string
	Scope           string
	Category        string
	Default         bool
	Deep            bool
	IncludeIfExists bool
	Commands        []string
	InstalledPaths  []string
	BundleIDs       []string
	Paths           []string
	GlobPaths       []string
	OrphanedRoots   []string
}

type hostCleanupCandidate struct {
	ID          string
	Name        string
	Description string
	Scope       string
	Category    string
	Path        string
	Size        int64
}

type hostCleanupOption struct {
	ID          string
	Name        string
	Description string
	Scope       string
	Category    string
	Items       []hostCleanupCandidate
	Size        int64
}

type hostCleanupDiscoveryOptions struct {
	Scope              string
	DeepAnalysis       bool
	Categories         []string
	IncludeIDs         []string
	ExcludeIDs         []string
	DriveRoot          string
	HomeDir            string
	TempDir            string
	ApplicationRoots   []string
	InstalledBundleIDs []string
	CommandAvailable   func(command string) bool
	PathExists         func(path string) bool
	Definitions        []hostCleanupDefinition
	installedBundleIDs map[string]bool
}

type hostCleanupRunOptions struct {
	Mode         hostCleanupMode
	Scope        string
	DeepAnalysis bool
	Categories   []string
	IncludeIDs   []string
	ExcludeIDs   []string
	Yes          bool
	Apply        bool
}

func newCleanupCmd() *cobra.Command {
	opts := hostCleanupRunOptions{Scope: hostCleanupScopeAll}
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Clean host and external-drive caches",
		Long: `Clean known safe cache and temporary storage locations on the host and,
when a managed drive is available, Drive Agent's external-drive cache roots.

Without --yes this command runs interactively and shows the reclaimable size for
each selectable option before deletion. Use scan for a read-only estimate, apply
for a confirmation-based cleanup, or --yes for non-interactive cleanup.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.Yes {
				opts.Mode = hostCleanupModeApply
				opts.Apply = true
			}
			if opts.Apply {
				opts.Mode = hostCleanupModeApply
			}
			return runHostCleanup(cmd, opts)
		},
	}
	addHostCleanupFlags(cmd, &opts)

	scanOpts := hostCleanupRunOptions{Scope: hostCleanupScopeAll, Mode: hostCleanupModeScan}
	scanCmd := &cobra.Command{
		Use:   "scan",
		Short: "Show reclaimable host/external cache space without deleting",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHostCleanup(cmd, scanOpts)
		},
	}
	addHostCleanupFlags(scanCmd, &scanOpts)

	applyOpts := hostCleanupRunOptions{Scope: hostCleanupScopeAll, Mode: hostCleanupModeApply, Apply: true}
	applyCmd := &cobra.Command{
		Use:   "apply",
		Short: "Delete default host/external cache targets after confirmation",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHostCleanup(cmd, applyOpts)
		},
	}
	addHostCleanupFlags(applyCmd, &applyOpts)

	interactiveOpts := hostCleanupRunOptions{Scope: hostCleanupScopeAll, Mode: hostCleanupModeInteractive}
	interactiveCmd := &cobra.Command{
		Use:   "interactive",
		Short: "Choose cache cleanup options interactively",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHostCleanup(cmd, interactiveOpts)
		},
	}
	addHostCleanupFlags(interactiveCmd, &interactiveOpts)

	deepOpts := hostCleanupRunOptions{Scope: hostCleanupScopeAll, Mode: hostCleanupModeScan, DeepAnalysis: true}
	deepCmd := &cobra.Command{
		Use:   "deep-analysis",
		Short: "Find known cache/temp leftovers even when apps are not installed",
		Long: `Find known safe cache and temporary storage locations even when the
related app or command is not currently installed. This is useful for cleaning
leftovers from tools that were previously installed on the host or external
drive.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if deepOpts.Yes || deepOpts.Apply {
				deepOpts.Mode = hostCleanupModeApply
				deepOpts.Apply = true
			}
			return runHostCleanup(cmd, deepOpts)
		},
	}
	addHostCleanupFlags(deepCmd, &deepOpts)

	targetsCmd := &cobra.Command{
		Use:   "targets",
		Short: "List known host cleanup target IDs",
		RunE:  runHostCleanupTargets,
	}

	cmd.AddCommand(scanCmd)
	cmd.AddCommand(applyCmd)
	cmd.AddCommand(interactiveCmd)
	cmd.AddCommand(deepCmd)
	cmd.AddCommand(targetsCmd)
	return cmd
}

func addHostCleanupFlags(cmd *cobra.Command, opts *hostCleanupRunOptions) {
	cmd.Flags().StringVar(&opts.Scope, "scope", opts.Scope, "Cleanup scope: all, host, external")
	cmd.Flags().StringSliceVar(&opts.Categories, "category", nil, "Limit to categories (cache, temp, app-cache, browser-cache, build-cache, log)")
	cmd.Flags().StringSliceVar(&opts.IncludeIDs, "include", nil, "Include target IDs in addition to defaults (comma-separated or repeated)")
	cmd.Flags().StringSliceVar(&opts.ExcludeIDs, "exclude", nil, "Exclude target IDs (comma-separated or repeated)")
	cmd.Flags().BoolVar(&opts.Yes, "yes", false, "Skip prompts and delete selected targets")
	cmd.Flags().BoolVar(&opts.Apply, "apply", opts.Apply, "Delete selected targets instead of only scanning")
}

func runHostCleanup(cmd *cobra.Command, opts hostCleanupRunOptions) error {
	discovery, err := hostCleanupDiscoveryFromRunOptions(opts)
	if err != nil {
		return err
	}
	options, err := discoverHostCleanupOptions(discovery)
	if err != nil {
		return err
	}
	if len(options) == 0 {
		ui.Info("No host cleanup targets found.")
		return nil
	}

	if opts.Mode == hostCleanupModeDefault {
		opts.Mode = hostCleanupModeInteractive
	}

	switch opts.Mode {
	case hostCleanupModeScan:
		printHostCleanupOptions("Host Cleanup Scan", options)
		ui.DimText("Run 'drive-agent host cleanup apply' to delete these targets.")
		return nil
	case hostCleanupModeInteractive:
		selected := selectHostCleanupOptions(options)
		if len(selected) == 0 {
			ui.Info("No cleanup options selected.")
			return nil
		}
		printHostCleanupOptions("Selected Host Cleanup", selected)
		if !ui.Confirm("Delete selected host cleanup targets?", false) {
			fmt.Println("Aborted.")
			return nil
		}
		return deleteHostCleanupOptions(selected, discovery)
	case hostCleanupModeApply:
		printHostCleanupOptions("Host Cleanup Plan", options)
		if !opts.Yes && !ui.Confirm("Delete these host cleanup targets?", false) {
			fmt.Println("Aborted.")
			return nil
		}
		return deleteHostCleanupOptions(options, discovery)
	default:
		return fmt.Errorf("unknown host cleanup mode")
	}
}

func hostCleanupDiscoveryFromRunOptions(opts hostCleanupRunOptions) (hostCleanupDiscoveryOptions, error) {
	scope, err := normalizeHostCleanupScope(opts.Scope)
	if err != nil {
		return hostCleanupDiscoveryOptions{}, err
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return hostCleanupDiscoveryOptions{}, fmt.Errorf("resolve home directory: %w", err)
	}
	tempDir := os.TempDir()

	driveRoot, driveErr := filesystem.FindDriveRoot("")
	if scopeRequiresExternal(scope) && driveErr != nil {
		if scope == hostCleanupScopeExternal {
			return hostCleanupDiscoveryOptions{}, fmt.Errorf("external cleanup requires a drive-agent managed drive: %w", driveErr)
		}
		ui.Warning("External drive cleanup skipped: %v", driveErr)
		scope = hostCleanupScopeHost
	}

	return hostCleanupDiscoveryOptions{
		Scope:            scope,
		DeepAnalysis:     opts.DeepAnalysis,
		Categories:       opts.Categories,
		IncludeIDs:       opts.IncludeIDs,
		ExcludeIDs:       opts.ExcludeIDs,
		DriveRoot:        driveRoot,
		HomeDir:          homeDir,
		TempDir:          tempDir,
		CommandAvailable: shell.IsCommandAvailable,
		PathExists:       filesystem.Exists,
		Definitions:      defaultHostCleanupDefinitions(),
	}, nil
}

func normalizeHostCleanupScope(scope string) (string, error) {
	switch strings.TrimSpace(strings.ToLower(scope)) {
	case "", hostCleanupScopeAll:
		return hostCleanupScopeAll, nil
	case hostCleanupScopeHost, "host-drive", "local":
		return hostCleanupScopeHost, nil
	case hostCleanupScopeExternal, "external-drive", "drive":
		return hostCleanupScopeExternal, nil
	default:
		return "", fmt.Errorf("unknown cleanup scope %q", scope)
	}
}

func scopeRequiresExternal(scope string) bool {
	return scope == hostCleanupScopeAll || scope == hostCleanupScopeExternal
}

func runHostCleanupTargets(cmd *cobra.Command, args []string) error {
	ui.Header("Host Cleanup Targets")
	defs := defaultHostCleanupDefinitions()
	sort.Slice(defs, func(i, j int) bool {
		if defs[i].Scope != defs[j].Scope {
			return defs[i].Scope < defs[j].Scope
		}
		return defs[i].ID < defs[j].ID
	})
	fmt.Printf("  %-28s %-9s %-12s %-7s %s\n", "ID", "Scope", "Category", "Default", "Description")
	for _, def := range defs {
		defaultState := "no"
		if def.Default {
			defaultState = "yes"
		}
		fmt.Printf("  %-28s %-9s %-12s %-7s %s\n", def.ID, def.Scope, def.Category, defaultState, def.Description)
	}
	fmt.Println()
	ui.DimText("Use --include <id> or --exclude <id> with scan/apply/interactive/deep-analysis.")
	return nil
}

func discoverHostCleanupOptions(opts hostCleanupDiscoveryOptions) ([]hostCleanupOption, error) {
	if opts.Scope == "" {
		opts.Scope = hostCleanupScopeAll
	}
	if opts.HomeDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		opts.HomeDir = home
	}
	if opts.TempDir == "" {
		opts.TempDir = os.TempDir()
	}
	if len(opts.ApplicationRoots) == 0 {
		opts.ApplicationRoots = defaultApplicationRoots(opts.HomeDir)
	}
	if opts.CommandAvailable == nil {
		opts.CommandAvailable = shell.IsCommandAvailable
	}
	if opts.PathExists == nil {
		opts.PathExists = filesystem.Exists
	}
	if len(opts.Definitions) == 0 {
		opts.Definitions = defaultHostCleanupDefinitions()
	}
	if opts.installedBundleIDs == nil {
		opts.installedBundleIDs = collectInstalledBundleIDs(opts)
	}

	categoryFilter := stringSet(opts.Categories)
	includeIDs := stringSet(opts.IncludeIDs)
	excludeIDs := stringSet(opts.ExcludeIDs)
	seenPaths := map[string]bool{}
	var options []hostCleanupOption

	for _, def := range opts.Definitions {
		if !hostCleanupDefinitionInScope(def, opts.Scope) {
			continue
		}
		if len(categoryFilter) > 0 && !categoryFilter[def.Category] {
			continue
		}
		if excludeIDs[def.ID] {
			continue
		}
		if !shouldIncludeHostCleanupDefinition(def, opts, includeIDs) {
			continue
		}
		items, err := hostCleanupCandidatesForDefinition(def, opts, seenPaths)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			continue
		}
		option := hostCleanupOption{
			ID:          def.ID,
			Name:        def.Name,
			Description: def.Description,
			Scope:       def.Scope,
			Category:    def.Category,
			Items:       items,
		}
		for _, item := range items {
			option.Size += item.Size
		}
		options = append(options, option)
	}

	sort.Slice(options, func(i, j int) bool {
		if options[i].Scope != options[j].Scope {
			return options[i].Scope < options[j].Scope
		}
		if options[i].Category != options[j].Category {
			return options[i].Category < options[j].Category
		}
		return options[i].Name < options[j].Name
	})
	return options, nil
}

func hostCleanupDefinitionInScope(def hostCleanupDefinition, scope string) bool {
	return scope == hostCleanupScopeAll || def.Scope == scope
}

func shouldIncludeHostCleanupDefinition(def hostCleanupDefinition, opts hostCleanupDiscoveryOptions, includeIDs map[string]bool) bool {
	if includeIDs[def.ID] {
		return true
	}
	if opts.DeepAnalysis {
		return def.Deep || def.Default
	}
	if !def.Default {
		return false
	}
	if def.IncludeIfExists {
		return true
	}
	return hostCleanupDefinitionInstalled(def, opts)
}

func hostCleanupDefinitionInstalled(def hostCleanupDefinition, opts hostCleanupDiscoveryOptions) bool {
	for _, command := range def.Commands {
		if opts.CommandAvailable(command) {
			return true
		}
	}
	for _, bundleID := range def.BundleIDs {
		if opts.installedBundleIDs[bundleID] {
			return true
		}
	}
	for _, path := range def.InstalledPaths {
		expanded, err := expandHostCleanupPath(path, opts)
		if err == nil && opts.PathExists(expanded) {
			return true
		}
	}
	return false
}

func hostCleanupCandidatesForDefinition(def hostCleanupDefinition, opts hostCleanupDiscoveryOptions, seenPaths map[string]bool) ([]hostCleanupCandidate, error) {
	var candidates []hostCleanupCandidate
	if len(def.OrphanedRoots) > 0 {
		orphaned, err := orphanedAppleCleanupCandidates(def, opts, seenPaths)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, orphaned...)
	}
	for _, pathTemplate := range def.Paths {
		path, err := expandHostCleanupPath(pathTemplate, opts)
		if err != nil {
			return nil, err
		}
		candidate, ok, err := buildHostCleanupCandidate(def, path, opts, seenPaths)
		if err != nil {
			return nil, err
		}
		if ok {
			candidates = append(candidates, candidate)
		}
	}
	for _, globTemplate := range def.GlobPaths {
		glob, err := expandHostCleanupPath(globTemplate, opts)
		if err != nil {
			return nil, err
		}
		matches, err := filepath.Glob(glob)
		if err != nil {
			return nil, fmt.Errorf("invalid cleanup glob %q: %w", glob, err)
		}
		sort.Strings(matches)
		for _, match := range matches {
			candidate, ok, err := buildHostCleanupCandidate(def, match, opts, seenPaths)
			if err != nil {
				return nil, err
			}
			if ok {
				candidates = append(candidates, candidate)
			}
		}
	}
	return candidates, nil
}

func buildHostCleanupCandidate(def hostCleanupDefinition, path string, opts hostCleanupDiscoveryOptions, seenPaths map[string]bool) (hostCleanupCandidate, bool, error) {
	cleanPath := filepath.Clean(path)
	if !opts.PathExists(cleanPath) {
		return hostCleanupCandidate{}, false, nil
	}
	if err := validateHostCleanupPath(cleanPath, def.Scope, opts); err != nil {
		ui.Warning("Skipping unsafe cleanup target %s: %v", cleanPath, err)
		return hostCleanupCandidate{}, false, nil
	}
	info, err := os.Lstat(cleanPath)
	if err != nil {
		return hostCleanupCandidate{}, false, nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return hostCleanupCandidate{}, false, nil
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return hostCleanupCandidate{}, false, nil
	}
	abs, err := filepath.Abs(cleanPath)
	if err != nil {
		return hostCleanupCandidate{}, false, err
	}
	if seenPaths[abs] {
		return hostCleanupCandidate{}, false, nil
	}
	seenPaths[abs] = true

	size := info.Size()
	if info.IsDir() {
		size, _ = filesystem.DirSize(cleanPath)
	}
	return hostCleanupCandidate{
		ID:          def.ID,
		Name:        def.Name,
		Description: def.Description,
		Scope:       def.Scope,
		Category:    def.Category,
		Path:        cleanPath,
		Size:        size,
	}, true, nil
}

func validateHostCleanupPath(path, scope string, opts hostCleanupDiscoveryOptions) error {
	if hasParentTraversal(path) {
		return fmt.Errorf("path contains parent traversal")
	}
	if utils.IsSymlink(path) {
		return fmt.Errorf("path is a symlink")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if scope == hostCleanupScopeExternal {
		if opts.DriveRoot == "" {
			return errors.New("no drive root available")
		}
		return validatePathInsideCleanupRoot(abs, opts.DriveRoot, externalCleanupForbiddenRoots(opts.DriveRoot))
	}
	return validateHostLocalCleanupPath(abs, opts)
}

func validateHostLocalCleanupPath(abs string, opts hostCleanupDiscoveryOptions) error {
	forbidden := hostCleanupForbiddenRoots(opts.HomeDir, opts.TempDir)
	if isInsideCleanupRoot(abs, opts.HomeDir) {
		return validatePathInsideCleanupRoot(abs, opts.HomeDir, forbidden)
	}
	if isInsideCleanupRoot(abs, opts.TempDir) {
		return validatePathInsideCleanupRoot(abs, opts.TempDir, forbidden)
	}
	return fmt.Errorf("path is outside allowed host cleanup roots")
}

func validatePathInsideCleanupRoot(abs, root string, forbidden []string) error {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	realAbs := realOrClean(abs)
	realRoot := realOrClean(rootAbs)
	if !isInsideCleanupRoot(realAbs, realRoot) {
		return fmt.Errorf("path is outside allowed cleanup root %s", rootAbs)
	}
	for _, blocked := range forbidden {
		blockedAbs, err := filepath.Abs(blocked)
		if err != nil {
			continue
		}
		if filepath.Clean(abs) == filepath.Clean(blockedAbs) || realAbs == realOrClean(blockedAbs) {
			return fmt.Errorf("refusing to delete cleanup root %s", blockedAbs)
		}
	}
	return nil
}

func realOrClean(path string) string {
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.Clean(realPath)
}

func isInsideCleanupRoot(path, root string) bool {
	path = filepath.Clean(path)
	root = filepath.Clean(root)
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel))
}

func hostCleanupForbiddenRoots(homeDir, tempDir string) []string {
	return []string{
		homeDir,
		filepath.Join(homeDir, "Library"),
		filepath.Join(homeDir, "Library", "Caches"),
		filepath.Join(homeDir, "Library", "Logs"),
		filepath.Join(homeDir, "Library", "Saved Application State"),
		filepath.Join(homeDir, "Library", "Application Support"),
		filepath.Join(homeDir, ".cache"),
		tempDir,
	}
}

func externalCleanupForbiddenRoots(driveRoot string) []string {
	return []string{
		driveRoot,
		filepath.Join(driveRoot, "Caches"),
		filepath.Join(driveRoot, "DevData"),
		filepath.Join(driveRoot, ".drive-agent"),
	}
}

func hasParentTraversal(path string) bool {
	for _, part := range strings.Split(filepath.Clean(path), string(os.PathSeparator)) {
		if part == ".." {
			return true
		}
	}
	return false
}

func expandHostCleanupPath(template string, opts hostCleanupDiscoveryOptions) (string, error) {
	if strings.TrimSpace(template) == "" {
		return "", fmt.Errorf("empty cleanup path template")
	}
	path := template
	replacements := map[string]string{
		"{home}":  opts.HomeDir,
		"{drive}": opts.DriveRoot,
		"{tmp}":   opts.TempDir,
	}
	for token, value := range replacements {
		if strings.Contains(path, token) {
			if value == "" {
				return "", fmt.Errorf("cleanup path %q requires %s", template, token)
			}
			path = strings.ReplaceAll(path, token, value)
		}
	}
	if strings.HasPrefix(path, "~/") {
		path = filepath.Join(opts.HomeDir, strings.TrimPrefix(path, "~/"))
	}
	return filepath.Clean(path), nil
}

func printHostCleanupOptions(title string, options []hostCleanupOption) {
	ui.Header(title)
	var total int64
	for i, option := range options {
		fmt.Printf("  %2d. %-28s %-10s %-11s %10s\n",
			i+1,
			option.ID,
			option.Scope,
			option.Category,
			utils.FormatBytes(option.Size),
		)
		for _, item := range option.Items {
			fmt.Printf("      %s\n", item.Path)
		}
		total += option.Size
	}
	fmt.Println()
	fmt.Printf("  %sTotal reclaimable: %s%s\n", ui.Bold, utils.FormatBytes(total), ui.Reset)
	fmt.Println()
}

func selectHostCleanupOptions(options []hostCleanupOption) []hostCleanupOption {
	var selected []hostCleanupOption
	for _, option := range options {
		prompt := fmt.Sprintf("Clean %s (%s, %s)?", option.Name, option.ID, utils.FormatBytes(option.Size))
		if ui.Confirm(prompt, true) {
			selected = append(selected, option)
		}
	}
	return selected
}

func deleteHostCleanupOptions(options []hostCleanupOption, opts hostCleanupDiscoveryOptions) error {
	var freed int64
	deleted := 0
	failed := 0
	for _, option := range options {
		for _, item := range option.Items {
			size, err := deleteHostCleanupCandidate(item, opts)
			if err != nil {
				ui.Error("  Failed: %s: %v", item.Path, err)
				failed++
				continue
			}
			freed += size
			deleted++
			ui.Success("  Deleted: %s (%s)", item.Path, utils.FormatBytes(size))
		}
	}
	fmt.Println()
	ui.Info("Freed: %s", utils.FormatBytes(freed))
	ui.Info("Deleted: %d, Failed: %d", deleted, failed)
	if failed > 0 {
		return fmt.Errorf("%d cleanup target(s) failed", failed)
	}
	return nil
}

func deleteHostCleanupCandidate(item hostCleanupCandidate, opts hostCleanupDiscoveryOptions) (int64, error) {
	if err := validateHostCleanupPath(item.Path, item.Scope, opts); err != nil {
		return 0, err
	}
	info, err := os.Lstat(item.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return 0, fmt.Errorf("refusing to delete symlink")
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return 0, fmt.Errorf("refusing to delete non-regular file")
	}
	size := info.Size()
	if info.IsDir() {
		size, _ = filesystem.DirSize(item.Path)
	}
	if err := os.RemoveAll(item.Path); err != nil {
		return 0, err
	}
	return size, nil
}

func stringSet(values []string) map[string]bool {
	set := map[string]bool{}
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				set[part] = true
			}
		}
	}
	return set
}

func defaultApplicationRoots(homeDir string) []string {
	roots := []string{"/Applications", "/System/Applications"}
	if homeDir != "" {
		roots = append(roots, filepath.Join(homeDir, "Applications"))
	}
	return roots
}

func collectInstalledBundleIDs(opts hostCleanupDiscoveryOptions) map[string]bool {
	ids := map[string]bool{}
	for _, id := range opts.InstalledBundleIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			ids[id] = true
		}
	}
	for _, rootTemplate := range opts.ApplicationRoots {
		root, err := expandHostCleanupPath(rootTemplate, opts)
		if err != nil {
			continue
		}
		if !opts.PathExists(root) {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return nil
			}
			if strings.HasSuffix(entry.Name(), ".app") {
				if id := readBundleIdentifier(filepath.Join(path, "Contents", "Info.plist")); id != "" {
					ids[id] = true
				}
				return filepath.SkipDir
			}
			return nil
		})
	}
	return ids
}

func readBundleIdentifier(infoPlist string) string {
	out, err := exec.Command("/usr/libexec/PlistBuddy", "-c", "Print CFBundleIdentifier", infoPlist).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func orphanedAppleCleanupCandidates(def hostCleanupDefinition, opts hostCleanupDiscoveryOptions, seenPaths map[string]bool) ([]hostCleanupCandidate, error) {
	var candidates []hostCleanupCandidate
	for _, rootTemplate := range def.OrphanedRoots {
		root, err := expandHostCleanupPath(rootTemplate, opts)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			bundleID := orphanedAppleBundleID(entry.Name())
			if bundleID == "" || skipOrphanedAppleBundleID(bundleID) || opts.installedBundleIDs[bundleID] {
				continue
			}
			path := filepath.Join(root, entry.Name())
			info, err := os.Lstat(path)
			if err != nil || !info.IsDir() {
				continue
			}
			candidate, ok, err := buildHostCleanupCandidate(def, path, opts, seenPaths)
			if err != nil {
				return nil, err
			}
			if ok {
				candidates = append(candidates, candidate)
			}
		}
	}
	return candidates, nil
}

func orphanedAppleBundleID(name string) string {
	name = strings.TrimSuffix(name, ".savedState")
	if strings.Contains(name, "/") || !strings.Contains(name, ".") {
		return ""
	}
	if ext := filepath.Ext(name); ext == ".plist" || ext == ".png" || ext == ".binarycookies" || ext == ".log" {
		return ""
	}
	return name
}

func skipOrphanedAppleBundleID(bundleID string) bool {
	switch {
	case strings.HasPrefix(bundleID, "com.apple."):
		return true
	case strings.HasPrefix(bundleID, "com.apple"):
		return true
	case strings.HasSuffix(bundleID, ".ShipIt"):
		return true
	default:
		return false
	}
}

func defaultHostCleanupDefinitions() []hostCleanupDefinition {
	host := hostCleanupScopeHost
	external := hostCleanupScopeExternal
	return []hostCleanupDefinition{
		{ID: "npm-cache", Name: "npm cache", Description: "npm package cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"npm", "node"}, Paths: []string{"~/.npm"}},
		{ID: "pnpm-store", Name: "pnpm store", Description: "pnpm content-addressable package store", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"pnpm"}, Paths: []string{"~/Library/pnpm/store", "~/.pnpm-store"}},
		{ID: "yarn-cache", Name: "Yarn cache", Description: "Yarn package cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"yarn"}, Paths: []string{"~/Library/Caches/Yarn", "~/.cache/yarn"}},
		{ID: "bun-cache", Name: "Bun cache", Description: "Bun install cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"bun"}, Paths: []string{"~/.bun/install/cache", "~/Library/Caches/bun"}},
		{ID: "homebrew-cache", Name: "Homebrew cache", Description: "Homebrew download/build cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"brew"}, Paths: []string{"~/Library/Caches/Homebrew"}},
		{ID: "pip-cache", Name: "pip cache", Description: "Python pip cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"pip3", "pip", "python3"}, Paths: []string{"~/Library/Caches/pip", "~/.cache/pip"}},
		{ID: "pipx-cache", Name: "pipx cache", Description: "pipx package cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"pipx"}, Paths: []string{"~/Library/Caches/pipx", "~/.cache/pipx"}},
		{ID: "uv-cache", Name: "uv cache", Description: "uv Python package cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"uv"}, Paths: []string{"~/Library/Caches/uv", "~/.cache/uv"}},
		{ID: "poetry-cache", Name: "Poetry cache", Description: "Poetry package cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"poetry"}, Paths: []string{"~/Library/Caches/pypoetry", "~/.cache/pypoetry"}},
		{ID: "go-build-cache", Name: "Go build cache", Description: "Go compiler build cache", Scope: host, Category: "build-cache", Default: true, Deep: true, Commands: []string{"go"}, Paths: []string{"~/Library/Caches/go-build"}},
		{ID: "go-mod-download-cache", Name: "Go module download cache", Description: "Downloaded Go module archives", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"go"}, Paths: []string{"~/go/pkg/mod/cache"}},
		{ID: "cargo-cache", Name: "Cargo cache", Description: "Cargo registry and git caches", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"cargo"}, Paths: []string{"~/.cargo/registry/cache", "~/.cargo/git/db"}},
		{ID: "rustup-cache", Name: "rustup cache", Description: "rustup downloads and temporary files", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"rustup"}, Paths: []string{"~/.rustup/downloads", "~/.rustup/tmp"}},
		{ID: "gradle-cache", Name: "Gradle cache", Description: "Gradle caches and wrapper distributions", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"gradle"}, InstalledPaths: []string{"/Applications/Android Studio.app"}, Paths: []string{"~/.gradle/caches", "~/.gradle/wrapper/dists"}},
		{ID: "maven-repository-cache", Name: "Maven repository cache", Description: "Maven local dependency repository", Scope: host, Category: "cache", Default: false, Deep: true, Commands: []string{"mvn"}, Paths: []string{"~/.m2/repository"}},
		{ID: "xcode-derived-data", Name: "Xcode DerivedData", Description: "Xcode derived build products", Scope: host, Category: "build-cache", Default: true, Deep: true, Commands: []string{"xcodebuild"}, InstalledPaths: []string{"/Applications/Xcode.app"}, Paths: []string{"~/Library/Developer/Xcode/DerivedData", "~/Library/Developer/Xcode/Archives/DerivedData", "~/Library/Developer/Xcode/ModuleCache.noindex", "~/Library/Caches/com.apple.dt.Xcode"}},
		{ID: "swiftpm-cache", Name: "SwiftPM cache", Description: "Swift Package Manager caches", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"swift"}, Paths: []string{"~/Library/Caches/org.swift.swiftpm"}},
		{ID: "cocoapods-cache", Name: "CocoaPods cache", Description: "CocoaPods download cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"pod"}, Paths: []string{"~/Library/Caches/CocoaPods"}},
		{ID: "carthage-cache", Name: "Carthage cache", Description: "Carthage dependency cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"carthage"}, Paths: []string{"~/Library/Caches/org.carthage.CarthageKit"}},
		{ID: "expo-cache", Name: "Expo cache", Description: "Expo and EAS caches", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"expo", "eas"}, Paths: []string{"~/Library/Caches/expo", "~/.expo/cache"}},
		{ID: "playwright-cache", Name: "Playwright browser cache", Description: "Playwright downloaded browser cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"playwright"}, Paths: []string{"~/Library/Caches/ms-playwright", "~/.cache/ms-playwright"}},
		{ID: "cypress-cache", Name: "Cypress cache", Description: "Cypress downloaded binary cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"cypress"}, Paths: []string{"~/Library/Caches/Cypress", "~/.cache/Cypress"}},
		{ID: "puppeteer-cache", Name: "Puppeteer cache", Description: "Puppeteer downloaded browser cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"puppeteer"}, Paths: []string{"~/.cache/puppeteer", "~/Library/Caches/puppeteer"}},
		{ID: "selenium-cache", Name: "Selenium cache", Description: "Selenium Manager and webdriver caches", Scope: host, Category: "cache", Default: false, Deep: true, Paths: []string{"~/.cache/selenium", "~/.wdm"}},
		{ID: "chrome-browser-cache", Name: "Chrome browser cache", Description: "Google Chrome profile and browser caches", Scope: host, Category: "browser-cache", Default: true, Deep: true, BundleIDs: []string{"com.google.Chrome"}, InstalledPaths: []string{"/Applications/Google Chrome.app"}, Paths: []string{"~/Library/Caches/Google/Chrome"}, GlobPaths: []string{"~/Library/Application Support/Google/Chrome/*/Cache", "~/Library/Application Support/Google/Chrome/*/Code Cache", "~/Library/Application Support/Google/Chrome/*/GPUCache", "~/Library/Application Support/Google/Chrome/*/Media Cache", "~/Library/Application Support/Google/Chrome/*/Service Worker/CacheStorage", "~/Library/Application Support/Google/Chrome/*/GrShaderCache", "~/Library/Application Support/Google/Chrome/*/ShaderCache"}},
		{ID: "firefox-browser-cache", Name: "Firefox browser cache", Description: "Firefox profile and browser caches", Scope: host, Category: "browser-cache", Default: true, Deep: true, BundleIDs: []string{"org.mozilla.firefox"}, InstalledPaths: []string{"/Applications/Firefox.app"}, Paths: []string{"~/Library/Caches/Firefox", "~/Library/Caches/Mozilla"}, GlobPaths: []string{"~/Library/Application Support/Firefox/Profiles/*/cache2", "~/Library/Application Support/Firefox/Profiles/*/startupCache", "~/Library/Application Support/Firefox/Profiles/*/jumpListCache", "~/Library/Application Support/Firefox/Profiles/*/shader-cache"}},
		{ID: "safari-browser-cache", Name: "Safari browser cache", Description: "Safari cache and favicon cache", Scope: host, Category: "browser-cache", Default: true, Deep: true, BundleIDs: []string{"com.apple.Safari"}, InstalledPaths: []string{"/Applications/Safari.app", "/System/Applications/Safari.app"}, Paths: []string{"~/Library/Caches/com.apple.Safari", "~/Library/Containers/com.apple.Safari/Data/Library/Caches", "~/Library/Safari/Favicon Cache", "~/Library/Safari/Template Icons"}},
		{ID: "arc-browser-cache", Name: "Arc browser cache", Description: "Arc browser profile caches", Scope: host, Category: "browser-cache", Default: true, Deep: true, BundleIDs: []string{"company.thebrowser.Browser"}, InstalledPaths: []string{"/Applications/Arc.app"}, Paths: []string{"~/Library/Caches/company.thebrowser.Browser", "~/Library/Caches/CloudKit/company.thebrowser.Browser"}, GlobPaths: []string{"~/Library/Application Support/Arc/User Data/*/Cache", "~/Library/Application Support/Arc/User Data/*/Code Cache", "~/Library/Application Support/Arc/User Data/*/GPUCache", "~/Library/Application Support/Arc/User Data/*/Service Worker/CacheStorage"}},
		{ID: "brave-browser-cache", Name: "Brave browser cache", Description: "Brave profile and browser caches", Scope: host, Category: "browser-cache", Default: true, Deep: true, BundleIDs: []string{"com.brave.Browser"}, InstalledPaths: []string{"/Applications/Brave Browser.app"}, Paths: []string{"~/Library/Caches/BraveSoftware/Brave-Browser"}, GlobPaths: []string{"~/Library/Application Support/BraveSoftware/Brave-Browser/*/Cache", "~/Library/Application Support/BraveSoftware/Brave-Browser/*/Code Cache", "~/Library/Application Support/BraveSoftware/Brave-Browser/*/GPUCache", "~/Library/Application Support/BraveSoftware/Brave-Browser/*/Service Worker/CacheStorage"}},
		{ID: "edge-browser-cache", Name: "Microsoft Edge browser cache", Description: "Microsoft Edge profile and browser caches", Scope: host, Category: "browser-cache", Default: true, Deep: true, BundleIDs: []string{"com.microsoft.edgemac"}, InstalledPaths: []string{"/Applications/Microsoft Edge.app"}, Paths: []string{"~/Library/Caches/Microsoft Edge"}, GlobPaths: []string{"~/Library/Application Support/Microsoft Edge/*/Cache", "~/Library/Application Support/Microsoft Edge/*/Code Cache", "~/Library/Application Support/Microsoft Edge/*/GPUCache", "~/Library/Application Support/Microsoft Edge/*/Service Worker/CacheStorage"}},
		{ID: "chromium-browser-cache", Name: "Chromium browser cache", Description: "Chromium profile and browser caches", Scope: host, Category: "browser-cache", Default: false, Deep: true, BundleIDs: []string{"org.chromium.Chromium"}, InstalledPaths: []string{"/Applications/Chromium.app"}, Paths: []string{"~/Library/Caches/Chromium"}, GlobPaths: []string{"~/Library/Application Support/Chromium/*/Cache", "~/Library/Application Support/Chromium/*/Code Cache", "~/Library/Application Support/Chromium/*/GPUCache", "~/Library/Application Support/Chromium/*/Service Worker/CacheStorage"}},
		{ID: "openai-atlas-browser-cache", Name: "OpenAI Atlas browser cache", Description: "OpenAI Atlas browser caches", Scope: host, Category: "browser-cache", Default: true, Deep: true, BundleIDs: []string{"com.openai.atlas"}, InstalledPaths: []string{"/Applications/Atlas.app", "/Applications/OpenAI Atlas.app"}, Paths: []string{"~/Library/Caches/com.openai.atlas"}, GlobPaths: []string{"~/Library/Application Support/com.openai.atlas/*/Cache", "~/Library/Application Support/com.openai.atlas/*/Code Cache", "~/Library/Application Support/com.openai.atlas/*/GPUCache", "~/Library/Application Support/com.openai.atlas/*/Service Worker/CacheStorage"}},
		{ID: "turbo-cache", Name: "Turborepo cache", Description: "Turborepo global cache", Scope: host, Category: "build-cache", Default: true, Deep: true, Commands: []string{"turbo", "turborepo"}, Paths: []string{"~/.cache/turbo", "~/Library/Caches/turbo"}},
		{ID: "vite-cache", Name: "Vite cache", Description: "Vite temporary cache files", Scope: host, Category: "build-cache", Default: false, Deep: true, Paths: []string{"~/.vite"}},
		{ID: "docker-desktop-cache", Name: "Docker Desktop cache", Description: "Docker Desktop UI/application cache only", Scope: host, Category: "app-cache", Default: true, Deep: true, Commands: []string{"docker"}, InstalledPaths: []string{"/Applications/Docker.app"}, Paths: []string{"~/Library/Caches/com.docker.docker"}},
		{ID: "vscode-cache", Name: "VS Code cache", Description: "VS Code application caches", Scope: host, Category: "app-cache", Default: true, Deep: true, Commands: []string{"code"}, InstalledPaths: []string{"/Applications/Visual Studio Code.app"}, Paths: []string{"~/Library/Application Support/Code/Cache", "~/Library/Application Support/Code/CachedData", "~/Library/Application Support/Code/Code Cache", "~/Library/Application Support/Code/GPUCache"}},
		{ID: "cursor-cache", Name: "Cursor cache", Description: "Cursor application caches", Scope: host, Category: "app-cache", Default: true, Deep: true, Commands: []string{"cursor"}, InstalledPaths: []string{"/Applications/Cursor.app"}, Paths: []string{"~/Library/Application Support/Cursor/Cache", "~/Library/Application Support/Cursor/CachedData", "~/Library/Application Support/Cursor/Code Cache", "~/Library/Application Support/Cursor/GPUCache"}},
		{ID: "windsurf-cache", Name: "Windsurf cache", Description: "Windsurf application caches", Scope: host, Category: "app-cache", Default: true, Deep: true, Commands: []string{"windsurf"}, InstalledPaths: []string{"/Applications/Windsurf.app"}, Paths: []string{"~/Library/Application Support/Windsurf/Cache", "~/Library/Application Support/Windsurf/CachedData", "~/Library/Application Support/Windsurf/Code Cache", "~/Library/Application Support/Windsurf/GPUCache"}},
		{ID: "jetbrains-cache", Name: "JetBrains caches", Description: "JetBrains IDE cache directories", Scope: host, Category: "app-cache", Default: true, Deep: true, InstalledPaths: []string{"/Applications/IntelliJ IDEA.app", "/Applications/WebStorm.app", "/Applications/PyCharm.app", "/Applications/GoLand.app", "/Applications/PhpStorm.app", "/Applications/RubyMine.app"}, GlobPaths: []string{"~/Library/Caches/JetBrains/*"}},
		{ID: "android-studio-cache", Name: "Android Studio cache", Description: "Android Studio application caches", Scope: host, Category: "app-cache", Default: true, Deep: true, InstalledPaths: []string{"/Applications/Android Studio.app"}, GlobPaths: []string{"~/Library/Caches/Google/AndroidStudio*"}},
		{ID: "ghostty-cache", Name: "Ghostty cache", Description: "Ghostty cache directories", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"com.mitchellh.ghostty"}, InstalledPaths: []string{"/Applications/Ghostty.app"}, Paths: []string{"~/Library/Caches/com.mitchellh.ghostty"}},
		{ID: "ghostty-logs", Name: "Ghostty logs", Description: "Ghostty log directories", Scope: host, Category: "log", Default: true, Deep: true, BundleIDs: []string{"com.mitchellh.ghostty"}, InstalledPaths: []string{"/Applications/Ghostty.app"}, Paths: []string{"~/Library/Logs/com.mitchellh.ghostty", "~/Library/Logs/Ghostty"}},
		{ID: "homebrew-logs", Name: "Homebrew logs", Description: "Homebrew build and install logs", Scope: host, Category: "log", Default: true, Deep: true, Commands: []string{"brew"}, Paths: []string{"~/Library/Logs/Homebrew"}},
		{ID: "claude-code-cache", Name: "Claude Code cache", Description: "Claude Code npm CLI caches", Scope: host, Category: "app-cache", Default: true, Deep: true, Commands: []string{"claude"}, Paths: []string{"~/Library/Caches/claude-cli-nodejs", "~/.cache/claude-cli-nodejs"}},
		{ID: "codex-cache", Name: "Codex cache", Description: "Codex app and CLI caches", Scope: host, Category: "app-cache", Default: true, Deep: true, Commands: []string{"codex"}, BundleIDs: []string{"com.openai.codex"}, InstalledPaths: []string{"/Applications/Codex.app"}, Paths: []string{"~/Library/Caches/com.openai.codex", "~/Library/Application Support/Codex/Cache", "~/Library/Application Support/Codex/Code Cache", "~/Library/Application Support/Codex/GPUCache"}},
		{ID: "codex-logs", Name: "Codex logs", Description: "Codex app logs", Scope: host, Category: "log", Default: true, Deep: true, BundleIDs: []string{"com.openai.codex"}, InstalledPaths: []string{"/Applications/Codex.app"}, Paths: []string{"~/Library/Logs/com.openai.codex"}},
		{ID: "codexbar-cache", Name: "CodexBar cache", Description: "CodexBar caches", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"com.steipete.codexbar"}, InstalledPaths: []string{"/Applications/CodexBar.app"}, Paths: []string{"~/Library/Caches/CodexBar", "~/Library/Caches/com.steipete.codexbar", "~/Library/Application Support/CodexBar/Cache", "~/Library/Application Support/CodexBar/Code Cache", "~/Library/Application Support/CodexBar/GPUCache"}},
		{ID: "chatgpt-cache", Name: "ChatGPT cache", Description: "ChatGPT app caches", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"com.openai.chat"}, InstalledPaths: []string{"/Applications/ChatGPT.app"}, Paths: []string{"~/Library/Caches/ChatGPTHelper", "~/Library/Caches/com.openai.chat", "~/Library/Application Support/ChatGPT/Cache", "~/Library/Application Support/ChatGPT/Code Cache", "~/Library/Application Support/ChatGPT/GPUCache"}},
		{ID: "raycast-cache", Name: "Raycast cache", Description: "Raycast application caches", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"com.raycast.macos"}, InstalledPaths: []string{"/Applications/Raycast.app"}, Paths: []string{"~/Library/Caches/com.raycast.macos", "~/Library/Caches/SentryCrash/Raycast"}},
		{ID: "postman-cache", Name: "Postman cache", Description: "Postman application caches", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"com.postmanlabs.mac"}, InstalledPaths: []string{"/Applications/Postman.app"}, Paths: []string{"~/Library/Caches/com.postmanlabs.mac", "~/Library/Application Support/Postman/Cache", "~/Library/Application Support/Postman/Code Cache", "~/Library/Application Support/Postman/GPUCache"}},
		{ID: "github-desktop-cache", Name: "GitHub Desktop cache", Description: "GitHub Desktop caches and update cache", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"com.github.GitHubClient"}, InstalledPaths: []string{"/Applications/GitHub Desktop.app"}, Paths: []string{"~/Library/Caches/com.github.GitHubClient", "~/Library/Caches/com.github.GitHubClient.ShipIt"}},
		{ID: "github-desktop-logs", Name: "GitHub Desktop logs", Description: "GitHub Desktop logs", Scope: host, Category: "log", Default: true, Deep: true, BundleIDs: []string{"com.github.GitHubClient"}, InstalledPaths: []string{"/Applications/GitHub Desktop.app"}, Paths: []string{"~/Library/Logs/GitHub Desktop"}},
		{ID: "orbstack-cache", Name: "OrbStack cache", Description: "OrbStack application caches", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"dev.kdrag0n.MacVirt"}, InstalledPaths: []string{"/Applications/OrbStack.app"}, Paths: []string{"~/Library/Caches/dev.kdrag0n.MacVirt", "~/Library/Caches/SentryCrash/OrbStack"}},
		{ID: "warp-cache", Name: "Warp cache", Description: "Warp terminal caches", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"dev.warp.Warp-Stable"}, InstalledPaths: []string{"/Applications/Warp.app"}, Paths: []string{"~/Library/Caches/dev.warp.Warp-Stable", "~/Library/Application Support/dev.warp.Warp-Stable/Cache", "~/Library/Application Support/dev.warp.Warp-Stable/Code Cache", "~/Library/Application Support/dev.warp.Warp-Stable/GPUCache"}},
		{ID: "iterm-cache", Name: "iTerm cache", Description: "iTerm application caches", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"com.googlecode.iterm2"}, InstalledPaths: []string{"/Applications/iTerm.app"}, Paths: []string{"~/Library/Caches/com.googlecode.iterm2"}},
		{ID: "obsidian-cache", Name: "Obsidian cache", Description: "Obsidian application caches", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"md.obsidian"}, InstalledPaths: []string{"/Applications/Obsidian.app"}, Paths: []string{"~/Library/Caches/md.obsidian", "~/Library/Application Support/obsidian/Cache", "~/Library/Application Support/obsidian/Code Cache", "~/Library/Application Support/obsidian/GPUCache"}},
		{ID: "lm-studio-cache", Name: "LM Studio cache", Description: "LM Studio application caches and logs", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"ai.elementlabs.lmstudio"}, InstalledPaths: []string{"/Applications/LM Studio.app"}, Paths: []string{"~/Library/Caches/ai.elementlabs.lmstudio", "~/Library/Application Support/LM Studio/Cache", "~/Library/Application Support/LM Studio/Code Cache", "~/Library/Application Support/LM Studio/GPUCache", "~/Library/Logs/LM Studio"}},
		{ID: "fork-cache", Name: "Fork cache", Description: "Fork Git client caches", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"com.DanPristupov.Fork"}, InstalledPaths: []string{"/Applications/Fork.app"}, Paths: []string{"~/Library/Caches/com.DanPristupov.Fork"}},
		{ID: "sublime-cache", Name: "Sublime Text cache", Description: "Sublime Text caches", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"com.sublimetext.4"}, InstalledPaths: []string{"/Applications/Sublime Text.app"}, Paths: []string{"~/Library/Caches/Sublime Text", "~/Library/Caches/com.sublimetext.4"}},
		{ID: "tableplus-cache", Name: "TablePlus cache", Description: "TablePlus caches", Scope: host, Category: "app-cache", Default: true, Deep: true, BundleIDs: []string{"com.tinyapp.TablePlus"}, InstalledPaths: []string{"/Applications/TablePlus.app"}, Paths: []string{"~/Library/Caches/com.tinyapp.TablePlus"}},
		{ID: "trivy-cache", Name: "Trivy cache", Description: "Trivy vulnerability database cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"trivy"}, Paths: []string{"~/Library/Caches/trivy", "~/.cache/trivy"}},
		{ID: "checkov-cache", Name: "Checkov cache", Description: "Checkov scanner cache", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"checkov"}, Paths: []string{"~/Library/Caches/checkov", "~/.cache/checkov"}},
		{ID: "wrangler-cache", Name: "Wrangler cache", Description: "Cloudflare Wrangler cache directories", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"wrangler"}, Paths: []string{"~/Library/Caches/wrangler", "~/.cache/wrangler"}},
		{ID: "localstack-cache", Name: "LocalStack cache", Description: "LocalStack CLI/application caches", Scope: host, Category: "cache", Default: true, Deep: true, Commands: []string{"localstack"}, Paths: []string{"~/.cache/localstack", "~/Library/Caches/localstack", "~/Library/Saved Application State/cloud.localstack.app.savedState"}},
		{ID: "orphaned-apple-app-caches", Name: "Orphaned Apple app caches", Description: "Bundle-ID cache directories for apps no longer installed", Scope: host, Category: "app-cache", Default: false, Deep: true, OrphanedRoots: []string{"~/Library/Caches"}},
		{ID: "orphaned-apple-app-logs", Name: "Orphaned Apple app logs", Description: "Bundle-ID log directories for apps no longer installed", Scope: host, Category: "log", Default: false, Deep: true, OrphanedRoots: []string{"~/Library/Logs", "~/Library/Saved Application State"}},
		{ID: "developer-temp", Name: "Developer temp files", Description: "Known developer-tool temporary files", Scope: host, Category: "temp", Default: false, Deep: true, IncludeIfExists: true, GlobPaths: []string{"{tmp}/go-build*", "{tmp}/npm-*", "{tmp}/yarn-*", "{tmp}/pnpm-*", "{tmp}/bun-*", "{tmp}/metro-*", "{tmp}/react-*", "{tmp}/jest_*", "{tmp}/playwright-*", "{tmp}/puppeteer-*", "{tmp}/vite-*", "{tmp}/turbo-*", "{tmp}/xcrun_db*"}},
		{ID: "external-npm-cache", Name: "External npm cache", Description: "Drive Agent external npm cache", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/npm"}},
		{ID: "external-pnpm-store", Name: "External pnpm store", Description: "Drive Agent external pnpm store", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/pnpm"}},
		{ID: "external-yarn-cache", Name: "External Yarn cache", Description: "Drive Agent external Yarn cache", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/yarn"}},
		{ID: "external-bun-cache", Name: "External Bun cache", Description: "Drive Agent external Bun cache", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/bun"}},
		{ID: "external-homebrew-cache", Name: "External Homebrew cache", Description: "Drive Agent external Homebrew cache", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/homebrew"}},
		{ID: "external-pip-cache", Name: "External pip cache", Description: "Drive Agent external pip cache", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/pip"}},
		{ID: "external-uv-cache", Name: "External uv cache", Description: "Drive Agent external uv cache", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/uv"}},
		{ID: "external-go-build-cache", Name: "External Go build cache", Description: "Drive Agent external Go build cache", Scope: external, Category: "build-cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/go-build"}},
		{ID: "external-cargo-cache", Name: "External Cargo cache", Description: "Drive Agent external Cargo cache", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/cargo"}},
		{ID: "external-gradle-cache", Name: "External Gradle cache", Description: "Drive Agent external Gradle cache", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/gradle"}},
		{ID: "external-maven-cache", Name: "External Maven cache", Description: "Drive Agent external Maven cache", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/maven"}},
		{ID: "external-playwright-cache", Name: "External Playwright cache", Description: "Drive Agent external Playwright browser cache", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/playwright"}},
		{ID: "external-cypress-cache", Name: "External Cypress cache", Description: "Drive Agent external Cypress cache", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/cypress"}},
		{ID: "external-expo-cache", Name: "External Expo cache", Description: "Drive Agent external Expo cache", Scope: external, Category: "cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/Caches/expo"}},
		{ID: "external-docker-build-cache", Name: "External Docker build cache", Description: "Drive Agent external Docker build cache root", Scope: external, Category: "build-cache", Default: true, Deep: true, IncludeIfExists: true, Paths: []string{"{drive}/DevData/docker-build-cache"}},
	}
}
