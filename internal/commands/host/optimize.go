package host

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"

	"github.com/spf13/cobra"

	"github.com/callum-baillie/drive-agent/internal/filesystem"
	"github.com/callum-baillie/drive-agent/internal/shell"
	"github.com/callum-baillie/drive-agent/internal/ui"
	"github.com/callum-baillie/drive-agent/internal/utils"
)

const (
	optimizeModeDefault optimizeMode = iota
	optimizeModeScan
	optimizeModeApply
	optimizeModeInteractive
)

type optimizeMode int

type optimizeOptions struct {
	Mode             optimizeMode
	Categories       []string
	IncludeIDs       []string
	ExcludeIDs       []string
	Yes              bool
	Apply            bool
	DriveRoot        string
	HomeDir          string
	TempDir          string
	CommandAvailable func(command string) bool
	CommandRunner    func(name string, args ...string) (string, error)
	PathExists       func(path string) bool
	CacheCleanup     []hostCleanupOption
}

type optimizeItem struct {
	ID              string
	Name            string
	Category        string
	Description     string
	Changes         []string
	Commands        []string
	EstimatedBytes  int64
	DefaultSelected bool
	AdvisoryOnly    bool
	Available       bool
	SkipReason      string
	Run             func() error
}

func newOptimizeCmd() *cobra.Command {
	opts := optimizeOptions{Mode: optimizeModeDefault}
	cmd := &cobra.Command{
		Use:   "optimize",
		Short: "Optimize host performance with safe macOS actions",
		Long: `Optimize the macOS host using fixed, tangible maintenance actions.

This is intentionally conservative: it shows an itemized plan, avoids fake RAM
cleaners and system-tuning gimmicks, and only applies selected actions after
confirmation or --yes.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.Yes || opts.Apply {
				opts.Mode = optimizeModeApply
			}
			return runHostOptimize(opts)
		},
	}
	addOptimizeFlags(cmd, &opts)

	scanOpts := optimizeOptions{Mode: optimizeModeScan}
	scanCmd := &cobra.Command{
		Use:   "scan",
		Short: "Show host optimization plan without applying changes",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHostOptimize(scanOpts)
		},
	}
	addOptimizeFlags(scanCmd, &scanOpts)

	applyOpts := optimizeOptions{Mode: optimizeModeApply, Apply: true}
	applyCmd := &cobra.Command{
		Use:   "apply",
		Short: "Apply selected host optimizations after confirmation",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHostOptimize(applyOpts)
		},
	}
	addOptimizeFlags(applyCmd, &applyOpts)

	interactiveOpts := optimizeOptions{Mode: optimizeModeInteractive}
	interactiveCmd := &cobra.Command{
		Use:   "interactive",
		Short: "Choose host optimization actions interactively",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHostOptimize(interactiveOpts)
		},
	}
	addOptimizeFlags(interactiveCmd, &interactiveOpts)

	targetsCmd := &cobra.Command{
		Use:   "targets",
		Short: "List available host optimization action IDs",
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Mode = optimizeModeScan
			items, err := buildOptimizePlan(defaultOptimizeOptions(opts))
			if err != nil {
				return err
			}
			printOptimizeTargets(items)
			return nil
		},
	}

	cmd.AddCommand(scanCmd)
	cmd.AddCommand(applyCmd)
	cmd.AddCommand(interactiveCmd)
	cmd.AddCommand(targetsCmd)
	return cmd
}

func addOptimizeFlags(cmd *cobra.Command, opts *optimizeOptions) {
	cmd.Flags().StringSliceVar(&opts.Categories, "category", nil, "Limit to categories (cpu, memory, gpu, storage)")
	cmd.Flags().StringSliceVar(&opts.IncludeIDs, "include", nil, "Include action IDs in addition to defaults")
	cmd.Flags().StringSliceVar(&opts.ExcludeIDs, "exclude", nil, "Exclude action IDs")
	cmd.Flags().BoolVar(&opts.Yes, "yes", false, "Skip prompts and apply default selected actions")
	cmd.Flags().BoolVar(&opts.Apply, "apply", opts.Apply, "Apply selected optimizations instead of only scanning")
}

func runHostOptimize(opts optimizeOptions) error {
	opts = defaultOptimizeOptions(opts)
	items, err := buildOptimizePlan(opts)
	if err != nil {
		return err
	}
	items = filterOptimizeItems(items, opts)
	if len(items) == 0 {
		ui.Info("No host optimization actions matched.")
		return nil
	}
	if opts.Mode == optimizeModeDefault {
		opts.Mode = optimizeModeInteractive
	}

	switch opts.Mode {
	case optimizeModeScan:
		printOptimizePlan("Host Optimize Scan", items)
		ui.DimText("Run 'drive-agent host optimize interactive' or 'drive-agent host optimize apply --yes' to apply selected actions.")
		return nil
	case optimizeModeInteractive:
		selected := selectOptimizeItems(items)
		if len(selected) == 0 {
			ui.Info("No optimization actions selected.")
			return nil
		}
		printOptimizePlan("Selected Host Optimizations", selected)
		if !ui.Confirm("Apply selected host optimizations?", false) {
			fmt.Println("Aborted.")
			return nil
		}
		return applyOptimizeItems(selected)
	case optimizeModeApply:
		selected := optimizeApplySelection(items, opts)
		printOptimizePlan("Host Optimize Plan", selected)
		if len(selected) == 0 {
			ui.Info("No applyable optimization actions selected.")
			return nil
		}
		if !opts.Yes && !ui.Confirm("Apply these host optimizations?", false) {
			fmt.Println("Aborted.")
			return nil
		}
		return applyOptimizeItems(selected)
	default:
		return fmt.Errorf("unknown optimize mode")
	}
}

func defaultOptimizeOptions(opts optimizeOptions) optimizeOptions {
	if opts.CommandAvailable == nil {
		opts.CommandAvailable = shell.IsCommandAvailable
	}
	if opts.CommandRunner == nil {
		opts.CommandRunner = shell.RunCommand
	}
	if opts.PathExists == nil {
		opts.PathExists = filesystem.Exists
	}
	if opts.HomeDir == "" {
		opts.HomeDir, _ = os.UserHomeDir()
	}
	if opts.TempDir == "" {
		opts.TempDir = os.TempDir()
	}
	if opts.DriveRoot == "" {
		if driveRoot, err := filesystem.FindDriveRoot(""); err == nil {
			opts.DriveRoot = driveRoot
		}
	}
	return opts
}

func buildOptimizePlan(opts optimizeOptions) ([]optimizeItem, error) {
	if runtime.GOOS != "darwin" {
		return nil, fmt.Errorf("host optimize currently supports macOS only")
	}

	cacheCleanup, cacheBytes := opts.CacheCleanup, int64(0)
	if cacheCleanup == nil {
		scope := hostCleanupScopeHost
		if opts.DriveRoot != "" {
			scope = hostCleanupScopeAll
		}
		discovery := hostCleanupDiscoveryOptions{
			Scope:            scope,
			HomeDir:          opts.HomeDir,
			TempDir:          opts.TempDir,
			DriveRoot:        opts.DriveRoot,
			CommandAvailable: opts.CommandAvailable,
			PathExists:       opts.PathExists,
			Definitions:      defaultHostCleanupDefinitions(),
		}
		var err error
		cacheCleanup, err = discoverHostCleanupOptions(discovery)
		if err != nil {
			return nil, err
		}
	}
	for _, option := range cacheCleanup {
		cacheBytes += option.Size
	}

	items := []optimizeItem{
		{
			ID:           "cpu-pressure-report",
			Name:         "CPU pressure report",
			Category:     "cpu",
			Description:  "Show top CPU consumers so the user can quit real offenders instead of applying fake tuning.",
			Changes:      []string{"No system changes; reports top user-visible CPU consumers."},
			Commands:     []string{"ps -arcwwwxo pid,pcpu,pmem,comm | head"},
			AdvisoryOnly: true,
			Available:    true,
		},
		{
			ID:              "external-generated-time-machine-exclusions",
			Name:            "Exclude generated external-drive folders from Time Machine",
			Category:        "cpu",
			Description:     "Reduce backup CPU and I/O by excluding Drive Agent cache/build folders on the external drive.",
			Changes:         externalGeneratedDirs(opts.DriveRoot),
			Commands:        tmutilExclusionCommands(opts.DriveRoot),
			DefaultSelected: true,
			Available:       opts.DriveRoot != "",
			SkipReason:      "no managed external drive detected",
			Run: func() error {
				return applyTimeMachineExclusions(opts)
			},
		},
		{
			ID:           "memory-pressure-report",
			Name:         "Memory pressure report",
			Category:     "memory",
			Description:  "Show memory pressure and top memory consumers. RAM purge tricks are intentionally unsupported.",
			Changes:      []string{"No system changes; reports memory pressure and top resident-memory processes."},
			Commands:     []string{"memory_pressure", "ps -arcwwwxo pid,rss,pmem,comm | head"},
			AdvisoryOnly: true,
			Available:    true,
		},
		{
			ID:              "reduce-ui-motion-transparency",
			Name:            "Reduce UI motion and transparency",
			Category:        "gpu",
			Description:     "Lower compositor work by enabling macOS Reduce Motion and Reduce Transparency accessibility settings.",
			Changes:         []string{"Set ReduceMotionEnabled=true", "Set reduceTransparency=true"},
			Commands:        []string{"defaults write com.apple.Accessibility ReduceMotionEnabled -bool true", "defaults write com.apple.universalaccess reduceTransparency -bool true"},
			DefaultSelected: false,
			Available:       true,
			Run: func() error {
				return applyReduceMotionTransparency(opts)
			},
		},
		{
			ID:           "gpu-pressure-report",
			Name:         "GPU pressure report",
			Category:     "gpu",
			Description:  "Show likely GPU-heavy apps/processes. The command will not alter display modes or restart WindowServer.",
			Changes:      []string{"No system changes; reports common GPU-heavy app/process names when present."},
			Commands:     []string{"ps -arcwwwxo pid,pcpu,pmem,comm | egrep 'WindowServer|Simulator|Google Chrome|Firefox|Xcode|Adobe|Blender|Unity|Docker|OrbStack'"},
			AdvisoryOnly: true,
			Available:    true,
		},
		{
			ID:              "safe-cache-cleanup",
			Name:            "Clean safe caches and logs",
			Category:        "storage",
			Description:     "Reuse host cleanup's fixed safe cache/log target catalog; never deletes arbitrary user files.",
			Changes:         []string{"Delete selected cache/log/build-cache targets from the host and Drive Agent cache roots only."},
			Commands:        []string{"drive-agent host cleanup apply --yes"},
			EstimatedBytes:  cacheBytes,
			DefaultSelected: cacheBytes > 0,
			Available:       len(cacheCleanup) > 0,
			SkipReason:      "no safe cleanup targets found",
			Run: func() error {
				return applyOptimizeCacheCleanup(opts, cacheCleanup)
			},
		},
		{
			ID:              "homebrew-cache-cleanup",
			Name:            "Clean Homebrew cache",
			Category:        "storage",
			Description:     "Remove stale Homebrew downloads and old build cache entries.",
			Changes:         []string{"Run Homebrew cleanup for cache/old-version artifacts only."},
			Commands:        []string{"brew cleanup --prune=all -s"},
			DefaultSelected: opts.CommandAvailable("brew"),
			Available:       opts.CommandAvailable("brew"),
			SkipReason:      "Homebrew is not installed",
			Run: func() error {
				_, err := opts.CommandRunner("brew", "cleanup", "--prune=all", "-s")
				return err
			},
		},
		{
			ID:              "thin-local-time-machine-snapshots",
			Name:            "Thin local Time Machine snapshots",
			Category:        "storage",
			Description:     "Ask macOS to reclaim purgeable local snapshot space from the host boot volume.",
			Changes:         []string{"Run tmutil thinlocalsnapshots / 10000000000 4; this does not delete user files."},
			Commands:        []string{"tmutil thinlocalsnapshots / 10000000000 4"},
			DefaultSelected: false,
			Available:       opts.CommandAvailable("tmutil"),
			SkipReason:      "tmutil is not available",
			Run: func() error {
				_, err := opts.CommandRunner("tmutil", "thinlocalsnapshots", "/", "10000000000", "4")
				return err
			},
		},
		{
			ID:              "external-generated-spotlight-markers",
			Name:            "Mark external generated folders as no-index",
			Category:        "storage",
			Description:     "Reduce Spotlight churn by adding .metadata_never_index markers to generated cache/build folders only.",
			Changes:         metadataMarkerPaths(opts.DriveRoot),
			Commands:        metadataMarkerCommands(opts.DriveRoot),
			DefaultSelected: true,
			Available:       opts.DriveRoot != "",
			SkipReason:      "no managed external drive detected",
			Run: func() error {
				return applyMetadataNeverIndexMarkers(opts)
			},
		},
	}
	return items, nil
}

func filterOptimizeItems(items []optimizeItem, opts optimizeOptions) []optimizeItem {
	categoryFilter := stringSet(opts.Categories)
	includeIDs := stringSet(opts.IncludeIDs)
	excludeIDs := stringSet(opts.ExcludeIDs)
	var filtered []optimizeItem
	for _, item := range items {
		if len(categoryFilter) > 0 && !categoryFilter[item.Category] {
			continue
		}
		if excludeIDs[item.ID] {
			continue
		}
		if !item.Available && !includeIDs[item.ID] {
			continue
		}
		filtered = append(filtered, item)
	}
	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].Category != filtered[j].Category {
			return filtered[i].Category < filtered[j].Category
		}
		return filtered[i].ID < filtered[j].ID
	})
	return filtered
}

func optimizeApplySelection(items []optimizeItem, opts optimizeOptions) []optimizeItem {
	includeIDs := stringSet(opts.IncludeIDs)
	var selected []optimizeItem
	for _, item := range items {
		if item.Available && !item.AdvisoryOnly && (item.DefaultSelected || includeIDs[item.ID]) {
			selected = append(selected, item)
		}
	}
	return selected
}

func selectOptimizeItems(items []optimizeItem) []optimizeItem {
	var selected []optimizeItem
	for _, item := range items {
		if item.AdvisoryOnly || !item.Available {
			continue
		}
		prompt := fmt.Sprintf("Apply %s (%s)?", item.Name, item.ID)
		if item.EstimatedBytes > 0 {
			prompt = fmt.Sprintf("Apply %s (%s, %s reclaimable)?", item.Name, item.ID, utils.FormatBytes(item.EstimatedBytes))
		}
		if ui.Confirm(prompt, item.DefaultSelected) {
			selected = append(selected, item)
		}
	}
	return selected
}

func printOptimizePlan(title string, items []optimizeItem) {
	ui.Header(title)
	for i, item := range items {
		size := ""
		if item.EstimatedBytes > 0 {
			size = " " + utils.FormatBytes(item.EstimatedBytes)
		}
		state := "apply"
		if item.AdvisoryOnly {
			state = "report"
		} else if !item.Available {
			state = "skip"
		}
		fmt.Printf("  %2d. %-38s %-8s %-7s%s\n", i+1, item.ID, item.Category, state, size)
		fmt.Printf("      %s\n", item.Description)
		for _, change := range item.Changes {
			fmt.Printf("      - %s\n", change)
		}
		for _, command := range item.Commands {
			fmt.Printf("      $ %s\n", command)
		}
		if !item.Available && item.SkipReason != "" {
			fmt.Printf("      skipped: %s\n", item.SkipReason)
		}
	}
	fmt.Println()
}

func printOptimizeTargets(items []optimizeItem) {
	ui.Header("Host Optimize Targets")
	fmt.Printf("  %-40s %-8s %-8s %s\n", "ID", "Category", "Default", "Description")
	for _, item := range items {
		defaultState := "no"
		if item.DefaultSelected {
			defaultState = "yes"
		}
		fmt.Printf("  %-40s %-8s %-8s %s\n", item.ID, item.Category, defaultState, item.Description)
	}
}

func applyOptimizeItems(items []optimizeItem) error {
	failed := 0
	for _, item := range items {
		if item.Run == nil {
			continue
		}
		if err := item.Run(); err != nil {
			ui.Error("  Failed: %s: %v", item.ID, err)
			failed++
		} else {
			ui.Success("  Applied: %s", item.ID)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d optimization action(s) failed", failed)
	}
	return nil
}

func applyOptimizeCacheCleanup(opts optimizeOptions, cleanupOptions []hostCleanupOption) error {
	scope := hostCleanupScopeHost
	if opts.DriveRoot != "" {
		scope = hostCleanupScopeAll
	}
	return deleteHostCleanupOptions(cleanupOptions, hostCleanupDiscoveryOptions{
		Scope:            scope,
		DriveRoot:        opts.DriveRoot,
		HomeDir:          opts.HomeDir,
		TempDir:          opts.TempDir,
		CommandAvailable: opts.CommandAvailable,
		PathExists:       opts.PathExists,
		Definitions:      defaultHostCleanupDefinitions(),
	})
}

func applyTimeMachineExclusions(opts optimizeOptions) error {
	for _, dir := range externalGeneratedDirs(opts.DriveRoot) {
		if dir == "" || !opts.PathExists(dir) {
			continue
		}
		if _, err := opts.CommandRunner("tmutil", "addexclusion", "-p", dir); err != nil {
			return err
		}
	}
	return nil
}

func applyMetadataNeverIndexMarkers(opts optimizeOptions) error {
	for _, dir := range externalGeneratedDirs(opts.DriveRoot) {
		if dir == "" || !opts.PathExists(dir) {
			continue
		}
		marker := filepath.Join(dir, ".metadata_never_index")
		if err := os.WriteFile(marker, []byte(""), 0644); err != nil {
			return err
		}
	}
	return nil
}

func applyReduceMotionTransparency(opts optimizeOptions) error {
	if _, err := opts.CommandRunner("defaults", "write", "com.apple.Accessibility", "ReduceMotionEnabled", "-bool", "true"); err != nil {
		return err
	}
	_, err := opts.CommandRunner("defaults", "write", "com.apple.universalaccess", "reduceTransparency", "-bool", "true")
	return err
}

func externalGeneratedDirs(driveRoot string) []string {
	if driveRoot == "" {
		return nil
	}
	return []string{
		filepath.Join(driveRoot, "Caches"),
		filepath.Join(driveRoot, "BuildArtifacts"),
		filepath.Join(driveRoot, "DevData", "docker-build-cache"),
		filepath.Join(driveRoot, ".drive-agent", "logs"),
	}
}

func tmutilExclusionCommands(driveRoot string) []string {
	var commands []string
	for _, dir := range externalGeneratedDirs(driveRoot) {
		commands = append(commands, "tmutil addexclusion -p "+shell.ShellQuote(dir))
	}
	return commands
}

func metadataMarkerPaths(driveRoot string) []string {
	var markers []string
	for _, dir := range externalGeneratedDirs(driveRoot) {
		markers = append(markers, filepath.Join(dir, ".metadata_never_index"))
	}
	return markers
}

func metadataMarkerCommands(driveRoot string) []string {
	var commands []string
	for _, marker := range metadataMarkerPaths(driveRoot) {
		commands = append(commands, "touch "+shell.ShellQuote(marker))
	}
	return commands
}
