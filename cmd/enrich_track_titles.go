package cmd

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/scrape"
)

func runEnrichTrackTitles(args []string) error {
	fs := flag.NewFlagSet("enrich-track-titles", flag.ContinueOnError)
	dataDir := fs.String("data", "data", "Data directory containing the Otoha library")
	proxy := fs.String("proxy", "", "HTTP/SOCKS5 proxy override")
	dryRun := fs.Bool("dry-run", false, "Count matching tracks without updating their display titles")
	all := fs.Bool("all", false, "Check all imported works with eligible numbered tracks")
	source := fs.String("source", "all", "Check ASMR18 and ASMR.one (all), or only asmr18 or asmrone")
	interval := fs.Duration("interval", 0, "Minimum interval between DLsite requests (0 uses the configured interval)")
	after := fs.String("after", "", "In --all mode, resume after this RJ number")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if (*all && fs.NArg() != 0) || (!*all && (fs.NArg() != 1 || *after != "")) {
		return fmt.Errorf("use --all to check the library or specify one RJ number")
	}
	if *source != "all" && *source != "asmr18" && *source != "asmrone" {
		return fmt.Errorf("invalid --source %q, expected all, asmr18 or asmrone", *source)
	}
	if *interval < 0 {
		return fmt.Errorf("--interval cannot be negative")
	}
	var workno string
	if !*all {
		workno = dlsite.NormalizeWorkno(fs.Arg(0))
		if !strings.HasPrefix(workno, "RJ") {
			return fmt.Errorf("expected an RJ number, got %q", fs.Arg(0))
		}
	}
	if *after != "" {
		*after = dlsite.NormalizeWorkno(*after)
		if !strings.HasPrefix(*after, "RJ") {
			return fmt.Errorf("--after requires an RJ number")
		}
	}
	if _, err := os.Stat(config.Default(*dataDir).DBPath()); err != nil {
		return fmt.Errorf("open existing library: %w", err)
	}
	cfg, err := config.Load(*dataDir)
	if err != nil {
		return err
	}
	if *proxy != "" {
		cfg.ScraperProxy = *proxy
	}
	if *interval > 0 {
		cfg.ScraperIntervalSec = interval.Seconds()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	store, err := db.Open(cfg.DBPath())
	if err != nil {
		return err
	}
	defer store.Close()
	works, err := listTrackTitleWorks(ctx, store, *source, workno, *after)
	if err != nil {
		return err
	}
	enricher, err := scrape.NewTrackTitleEnricher(cfg)
	if err != nil {
		return err
	}
	var pendingASMR18 int
	for _, work := range works {
		for _, candidate := range work.ASMR18 {
			pendingASMR18 += candidate.GenericTitles
		}
	}
	fmt.Printf("Track title batch: candidates=%d, numbered ASMR18 tracks=%d, dry_run=%t\n",
		len(works), pendingASMR18, *dryRun)
	var checked, failed, reviewedASMR18, totalASMR18, totalAsmrOne int
	var last string
	defer func() {
		fmt.Printf("Track title batch finished: checked=%d/%d, failed=%d, ASMR18 tracks reviewed=%d/%d, ASMR18 matched=%d, ASMR.one matched=%d, last=%s, dry_run=%t\n",
			checked, len(works), failed, reviewedASMR18, pendingASMR18, totalASMR18, totalAsmrOne, last, *dryRun)
	}()
	for _, work := range works {
		result, err := enricher.Enrich(ctx, store, work, *dryRun)
		totalASMR18 += result.ASMR18Titles
		totalAsmrOne += result.AsmrOneTitles
		if err != nil {
			failed++
			fmt.Fprintf(os.Stderr, "%s: error=%v\n", work.Workno, err)
			if ctx.Err() != nil || scrape.IsTrackTitleAccessError(err) {
				return fmt.Errorf("stopped at %s: %w", work.Workno, err)
			}
			continue
		}
		last = work.Workno
		checked++
		for _, candidate := range work.ASMR18 {
			reviewedASMR18 += candidate.GenericTitles
		}
		fmt.Printf("%s: ASMR18=%d ASMR.one=%d no_timed_list=%t mismatched_groups=%d unmeasured_groups=%d\n",
			work.Workno, result.ASMR18Titles, result.AsmrOneTitles, result.NoTimedList,
			result.MismatchedGroups, result.UnmeasuredGroups)
	}
	if failed > 0 {
		return fmt.Errorf("%d works could not be checked", failed)
	}
	return nil
}

func listTrackTitleWorks(ctx context.Context, store *db.Store, source, workno, after string) ([]scrape.TrackTitleWork, error) {
	byWorkno := make(map[string]scrape.TrackTitleWork)
	if source != "asmr18" {
		if workno != "" {
			eligible, err := store.HasAsmrOneTrackTitleCandidate(ctx, workno)
			if err != nil {
				return nil, err
			}
			if eligible {
				byWorkno[workno] = scrape.TrackTitleWork{Workno: workno, AsmrOne: true}
			}
		} else {
			ids, err := store.ListAsmrOneTrackTitleCandidates(ctx)
			if err != nil {
				return nil, err
			}
			for _, id := range ids {
				byWorkno[id] = scrape.TrackTitleWork{Workno: id, AsmrOne: true}
			}
		}
	}
	if source != "asmrone" {
		var ids []string
		if workno != "" {
			ids = []string{workno}
		}
		candidates, err := store.ListASMR18TrackTitleCandidates(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, candidate := range candidates {
			work := byWorkno[candidate.Workno]
			work.Workno = candidate.Workno
			work.ASMR18 = append(work.ASMR18, candidate)
			byWorkno[candidate.Workno] = work
		}
	}
	works := make([]scrape.TrackTitleWork, 0, len(byWorkno))
	for id, work := range byWorkno {
		if id > after {
			works = append(works, work)
		}
	}
	slices.SortFunc(works, func(left, right scrape.TrackTitleWork) int {
		return strings.Compare(left.Workno, right.Workno)
	})
	return works, nil
}
