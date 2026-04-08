package commands

import (
	"fmt"
	"os"
	"time"

	"github.com/git-lfs/git-lfs/v3/fs"
	"github.com/git-lfs/git-lfs/v3/tools/humanize"
	"github.com/git-lfs/git-lfs/v3/tr"
	"github.com/insimo/cacheevict"
	"github.com/spf13/cobra"
)

var (
	cacheTrimMaxSize  string
	cacheTrimMaxFiles int64
	cacheTrimMaxAge   int64
)

func requireCacheDir() string {
	dir := cfg.LFSCacheDir()
	if dir == "" {
		Exit(tr.Tr.Get("lfs.cachedir is not configured"))
	}
	return dir
}

func cacheStatsCommand(cmd *cobra.Command, args []string) {
	requireCacheDir()

	objDir := cfg.Filesystem().CacheObjectDir()
	evCfg := fs.CacheEvictConfig(objDir)

	// Always scan the directory for actual stats.
	scanSize, scanFiles, err := cacheevict.Stats(evCfg)
	if err != nil {
		ExitWithError(err)
	}

	fmt.Printf("Cache directory: %s\n", objDir)
	fmt.Printf("Total size:      %s (%d bytes)\n", humanize.FormatBytes(uint64(scanSize)), scanSize)
	fmt.Printf("Total files:     %d\n", scanFiles)

	// If the mmap tracking file exists, show tracked stats and compare.
	if ch := cfg.Filesystem().CacheHandler(); ch != nil {
		trackedSize := ch.TotalSize()
		trackedFiles := ch.TotalFiles()

		fmt.Printf("Max size:        %s\n", formatLimit(cfg.Filesystem().CacheMaxSize))
		fmt.Printf("Max files:       %s\n", formatFileLimit(cfg.Filesystem().CacheMaxFiles))
		fmt.Printf("Hits:            %d\n", ch.Hits())
		fmt.Printf("Misses:          %d\n", ch.Misses())
		fmt.Printf("Hit ratio:       %.1f%%\n", ch.HitRatio()*100)

		if trackedSize != scanSize || trackedFiles != scanFiles {
			fmt.Fprintf(os.Stderr, "\nWarning: tracked counters differ from actual cache contents:\n")
			fmt.Fprintf(os.Stderr, "  Tracked size:  %s (%d bytes)\n", humanize.FormatBytes(uint64(trackedSize)), trackedSize)
			fmt.Fprintf(os.Stderr, "  Tracked files: %d\n", trackedFiles)
			fmt.Fprintf(os.Stderr, "If no concurrent git-lfs operations are running, run 'git lfs cache trim' to reconcile the counters.\n")
		}
	}
}

func cacheClearCommand(cmd *cobra.Command, args []string) {
	requireCacheDir()

	objDir := cfg.Filesystem().CacheObjectDir()
	evCfg := fs.CacheEvictConfig(objDir)

	// Get stats before clearing for the report.
	totalSize, totalFiles, _ := cacheevict.Stats(evCfg)

	if err := cacheevict.Clear(evCfg); err != nil {
		ExitWithError(err)
	}

	fmt.Printf("Removed %d files (%s)\n", totalFiles, humanize.FormatBytes(uint64(totalSize)))
}

func cacheTrimCommand(cmd *cobra.Command, args []string) {
	requireCacheDir()

	var maxSize, maxFiles int64
	var maxAge time.Duration

	if cacheTrimMaxSize != "" {
		v, err := humanize.ParseBytes(cacheTrimMaxSize)
		if err != nil {
			Exit(tr.Tr.Get("Invalid --max-size value: %s", err))
		}
		maxSize = int64(v)
	}
	maxFiles = cacheTrimMaxFiles
	if cacheTrimMaxAge > 0 {
		maxAge = time.Duration(cacheTrimMaxAge) * 24 * time.Hour
	}

	// Fall back to configured limits if no flags specified.
	if maxSize == 0 && maxFiles == 0 && maxAge == 0 {
		maxSize = cfg.Filesystem().CacheMaxSize
		maxFiles = cfg.Filesystem().CacheMaxFiles
	}

	if maxSize == 0 && maxFiles == 0 && maxAge == 0 {
		Exit(tr.Tr.Get("At least one of --max-size, --max-files, or --max-age must be specified (or configure lfs.cachemaxsize / lfs.cachemaxfiles)"))
	}

	objDir := cfg.Filesystem().CacheObjectDir()
	evCfg := fs.CacheEvictConfig(objDir)

	if err := cacheevict.Trim(evCfg, maxSize, maxFiles, maxAge); err != nil {
		ExitWithError(err)
	}

	// Show remaining stats.
	totalSize, totalFiles, _ := cacheevict.Stats(evCfg)
	fmt.Printf("Cache trimmed to %d files (%s)\n", totalFiles, humanize.FormatBytes(uint64(totalSize)))
}

func formatLimit(v int64) string {
	if v == 0 {
		return "unlimited"
	}
	return humanize.FormatBytes(uint64(v))
}

func formatFileLimit(v int64) string {
	if v == 0 {
		return "unlimited"
	}
	return fmt.Sprintf("%d", v)
}

func init() {
	RegisterCommand("cache", nil, func(cmd *cobra.Command) {
		statsCmd := NewCommand("stats", cacheStatsCommand)
		clearCmd := NewCommand("clear", cacheClearCommand)
		trimCmd := NewCommand("trim", cacheTrimCommand)
		trimCmd.Flags().StringVar(&cacheTrimMaxSize, "max-size", "", "Maximum cache size (e.g. 10G)")
		trimCmd.Flags().Int64Var(&cacheTrimMaxFiles, "max-files", 0, "Maximum number of files")
		trimCmd.Flags().Int64Var(&cacheTrimMaxAge, "max-age", 0, "Maximum age in days")
		cmd.AddCommand(statsCmd, clearCmd, trimCmd)
	})
}
