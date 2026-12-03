// Package main is the octoscope entry point.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/gfazioli/octoscope/internal/config"
	"github.com/gfazioli/octoscope/internal/dashcache"
	"github.com/gfazioli/octoscope/internal/github"
	"github.com/gfazioli/octoscope/internal/report"
	"github.com/gfazioli/octoscope/internal/ui"
	"io"
)

// version is what the binary reports. It is a var and not a const, and
// that is load-bearing: .goreleaser.yaml builds releases with
// -X main.version={{.Version}}, and the linker cannot patch a
// constant — it fails silently, with no warning. While this was a const
// the ldflag did nothing, so a released binary reported THIS string
// rather than its tag: a stale bump here shipped to everyone instead of
// showing up only in local builds. Measured before the change:
// `go build -ldflags "-X main.version=9.9.9-fromtag"` still printed
// 0.31.0.
var version = "0.41.3"

// cliOverrides tracks settings the user passed on the command line.
// Pointers carry "was set" semantics: a nil field means "no CLI
// override for this key, fall back to the config file (or the
// built-in default if the file omits it too)".
type cliOverrides struct {
	refresh    *time.Duration
	compact    *bool
	publicOnly *bool
	theme      *string
	noSponsor  *bool
	noColor    *bool

	// plain / json select a non-interactive run: fetch once, print a
	// static summary, exit — no TUI. They are run modes rather than
	// config overrides (no config-file fallback), so plain bools suffice.
	// Mutually exclusive; parseArgs rejects both at once.
	plain bool
	json  bool

	// activity opts the recent-activity feed into the non-interactive
	// report (#125). Off by default because it costs an extra REST
	// request that most --json runs — the ones that only want counters —
	// would pay for nothing. Only meaningful with --plain / --json;
	// parseArgs rejects it on its own rather than silently ignoring it.
	activity bool

	// inbox opts the notification inbox into the non-interactive report
	// (#185). The same trade as activity — one extra REST request most
	// runs would pay for nothing — so the same shape: off by default,
	// only meaningful with --plain / --json, rejected on its own.
	inbox bool

	// themeList selects the "--theme list" run mode: print the available
	// palettes (with a colour preview unless NO_COLOR) and exit. No fetch,
	// no auth, no TUI.
	themeList bool

	// scan selects the "--scan" run mode (#66): sweep the default branch
	// of every repository the dashboard lists, print the report, exit.
	// Plain text unless --json.
	scan bool
}

func main() {
	userLogin, configPath, cli, ok := parseArgs(os.Args[1:])
	if !ok {
		// parseArgs already printed version / help / error and told
		// the caller "done". Exit cleanly.
		return
	}

	// --theme list: print the palettes and exit before touching config,
	// auth or the network. Honours NO_COLOR (names only — a colour
	// preview under NO_COLOR is meaningless).
	if cli.themeList {
		ui.PrintThemeList(os.Stdout, noColorActive(cli.noColor != nil, os.Getenv("NO_COLOR")))
		return
	}

	if configPath == "" {
		configPath = config.DefaultPath()
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "octoscope: %v\n", err)
		os.Exit(1)
	}

	// CLI flags override file values. Defaults() fills any gap.
	if cli.refresh != nil {
		cfg.RefreshInterval = *cli.refresh
	}
	if cli.compact != nil {
		cfg.Compact = *cli.compact
	}
	if cli.publicOnly != nil {
		cfg.PublicOnly = *cli.publicOnly
	}
	if cli.theme != nil {
		cfg.Theme = *cli.theme
	}
	if cli.noSponsor != nil {
		// --no-sponsor is one-directional: present means "force off".
		cfg.ShowSponsor = false
	}

	// Validate theme name before booting the model so a typo surfaces
	// as a clear startup error instead of a silent fallback. Done before
	// the NO_COLOR override so a "--theme bogus" still errors even when
	// NO_COLOR would otherwise mask it with the monochrome fallback.
	if !ui.IsValidTheme(cfg.Theme) {
		fmt.Fprintf(os.Stderr,
			"octoscope: unknown theme %q (valid: %s)\n",
			cfg.Theme, strings.Join(ui.ThemeNames(), ", "))
		os.Exit(2)
	}

	// Same treatment for the view-preference keys (#35): a typo'd
	// default_sort / default_work_filter / default_star_history
	// surfaces at startup instead of silently falling back. Unlike
	// the theme, an empty value is fine — it means "built-in default".
	validateViewPrefKey("default_sort", cfg.DefaultSort, ui.IsValidSortKey, ui.SortKeys)
	validateViewPrefKey("default_work_filter", cfg.DefaultWorkFilter, ui.IsValidWorkFilterKey, ui.WorkFilterKeys)
	validateViewPrefKey("default_star_history", cfg.DefaultStarHistory, ui.IsValidStarHistoryKey, ui.StarHistoryKeys)

	// NO_COLOR (the de-facto env convention, https://no-color.org) and
	// the --no-color flag force the zero-chroma monochrome palette,
	// overriding any configured / --theme value and dropping the accent
	// override (a hex accent would re-introduce colour). It's an
	// environment directive for this run only — ui.Model keeps the
	// file's theme / accent_color keys untouched on persist (see
	// Options.NoColor), so the user's real theme survives unsetting it.
	noColor := noColorActive(cli.noColor != nil, os.Getenv("NO_COLOR"))
	if noColor {
		cfg.Theme = "monochrome"
		cfg.AccentColor = ""
	}

	// The dashboard snapshot (#65). Resolved before the non-interactive
	// modes return, although none of them reads or writes it, so that
	// turning dashboard_cache off deletes an existing snapshot at the
	// next launch of any kind.
	cacheDir := dashboardCacheDir(cfg.DashboardCache, dashcache.Dir, os.Stderr)

	client, err := github.New(userLogin, github.Options{
		PublicOnly:   cfg.PublicOnly,
		CommitCounts: cfg.CommitCounts,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "octoscope: %v\n", err)
		os.Exit(1)
	}
	client.SetWatchRepos(cfg.WatchRepos)

	// Non-interactive modes fetch once and print, never entering the TUI
	// / alt-screen. Placed after client setup so watched repos and review
	// requests are part of the same fetch the dashboard would run.
	if cli.scan {
		if err := runSweep(os.Stdout, os.Stderr, client, cli.json); err != nil {
			fmt.Fprintf(os.Stderr, "octoscope: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if cli.plain || cli.json {
		req := reportRequest{json: cli.json, activity: cli.activity, inbox: cli.inbox}
		if err := runNonInteractive(os.Stdout, client, req); err != nil {
			fmt.Fprintf(os.Stderr, "octoscope: %v\n", err)
			os.Exit(1)
		}
		return
	}

	model := ui.NewModel(client, version, modelOptions(cfg, cli, configPath, noColor, cacheDir))
	p := tea.NewProgram(model, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "octoscope: %v\n", err)
		os.Exit(1)
	}
}

// modelOptions is what the TUI is launched with: cfg as main resolved
// it (file, then flags, then NO_COLOR), plus the two facts about this run
// that the config cannot carry — whether colour was forced off, and
// whether the theme was named on the command line, which is what keeps a
// seasonal theme out of the run. Its own function so the wiring has a
// test: a field dropped here fails nowhere else.
func modelOptions(cfg config.Config, cli cliOverrides, configPath string, noColor bool, cacheDir string) ui.Options {
	return ui.Options{
		Interval:      cfg.RefreshInterval,
		Compact:       cfg.Compact,
		ConfigPath:    configPath,
		Theme:         cfg.Theme,
		AccentColor:   cfg.AccentColor,
		SeasonalTheme: cfg.SeasonalTheme,
		FromFlags: ui.FromFlags{
			Interval:    cli.refresh != nil,
			Compact:     cli.compact != nil,
			PublicOnly:  cli.publicOnly != nil,
			Theme:       cli.theme != nil,
			ShowSponsor: cli.noSponsor != nil,
		},
		DefaultSort:        cfg.DefaultSort,
		DefaultWorkFilter:  cfg.DefaultWorkFilter,
		DefaultStarHistory: cfg.DefaultStarHistory,
		PinnedRepos:        cfg.PinnedRepos,
		PinnedIssues:       cfg.PinnedIssues,
		ShowSponsor:        cfg.ShowSponsor,
		CheckForUpdates:    cfg.CheckForUpdates,
		CheckServiceStatus: cfg.CheckServiceStatus,
		CommitCounts:       cfg.CommitCounts,
		NoColor:            noColor,
		DashboardCacheDir:  cacheDir,
	}
}

// dashboardCacheDir is where the dashboard keeps its snapshot, or "" when
// it keeps none. With the cache off it also deletes any snapshot already
// there: a cache the user turned off should not stay behind holding
// their private repository names, and a deletion that fails says so on
// stderr rather than leave them believing it happened (Codex on #238). A
// cache directory that cannot be resolved turns the feature off rather
// than failing the launch.
func dashboardCacheDir(enabled bool, dir func() (string, error), stderr io.Writer) string {
	d, err := dir()
	if err != nil {
		return ""
	}
	if !enabled {
		if err := dashcache.Purge(d); err != nil {
			fmt.Fprintf(stderr, "octoscope: dashboard_cache is off, but the dashboard snapshot in %s could not be deleted: %v\n", d, err)
		}
		return ""
	}
	return d
}

// extraFetchTimeout bounds each optional request (--activity, --inbox) on
// its own, separate from the dashboard fetch's 30s. Shorter, because each
// is one REST call against a single page rather than the whole GraphQL
// document.
const extraFetchTimeout = 10 * time.Second

// reportRequest is what a non-interactive run was asked to print: the
// format, and which of the opt-in extras to fetch. A struct rather than a
// row of bools, so a call site says which extra it turns on.
type reportRequest struct {
	json     bool // RenderJSON rather than RenderPlain
	activity bool // --activity: attach the recent-activity feed
	inbox    bool // --inbox: attach the unread notification inbox
}

// runNonInteractive performs a single dashboard fetch and prints it to
// stdout — as JSON when asJSON is true, otherwise a plain-text summary —
// then returns. It honours the client's public-only filter (applied here
// the same way the TUI applies it at render time) and never starts the
// BubbleTea program. Every request goes through the TUI's transient-5xx
// retry (github.RetryTransient), with the TUI's 30s per attempt for the
// dashboard fetch.
// reportSource is the part of *github.Client that the non-interactive
// report actually uses. It exists so runNonInteractive can be driven by a
// test: the concrete client resolves its own transport in github.New —
// an oauth2 client when a token is found, http.DefaultClient when none is
// — and points it at api.github.com, with no seam a test could redirect.
// So no test could assert that --activity really issues a request. Both
// review passes on #186 landed on the same gap: every test stayed green
// with the FetchEvents call deleted.
type reportSource interface {
	FetchStats(ctx context.Context) (*github.Stats, error)
	FetchEvents(ctx context.Context, login string) ([]github.Event, error)
	FetchNotifications(ctx context.Context) ([]github.Notification, error)
	PublicOnly() bool
	OwnTraffic(now time.Time) github.OwnTraffic
}

// transientBackoff is the first wait between retries of a transient 5xx
// in the non-interactive report — github.TransientBackoff, the TUI's. A
// variable for the tests, which set it to zero rather than sleep through
// 0.8 s and 1.6 s on every retry they drive.
var transientBackoff = github.TransientBackoff

// retryReport runs one request of the report under the dashboard's retry
// policy, each attempt with its own timeout. This path is the one a cron
// job or a script runs, with nobody watching to press `r`, so a 502 the
// dashboard rides out must not fail it on the first try (#224).
func retryReport[T any](timeout time.Duration, fetch func(context.Context) (T, error)) (T, error) {
	return github.RetryTransient(fetch, github.TransientAttempts, transientBackoff, timeout)
}

func runNonInteractive(w io.Writer, client reportSource, req reportRequest) error {
	stats, err := retryReport(30*time.Second, client.FetchStats)
	if err != nil {
		return err
	}
	publicOnly := client.PublicOnly()
	if publicOnly {
		stats = stats.Public()
	}

	rep := report.FromStats(stats, version, time.Now().UTC(), publicOnly)

	// After the stats, because the events endpoint has no `viewer` form:
	// it needs the login, and FetchStats is what resolves it.
	//
	// Its own deadline, deliberately, rather than the remainder of the
	// stats one. Sharing a 30s budget means a FetchStats that took 29.9s
	// hands this ~100ms and the request is cancelled mid-flight — so a
	// slow GraphQL call would fail the run for a reason that has nothing
	// to do with the events endpoint, and the slower the account the more
	// often. A second budget costs a longer worst case and buys a failure
	// that means what it says.
	//
	// It *is* a failure, not a degradation: the schema has two states for
	// this field, absent and empty, and neither of them means "we asked
	// and it broke". Emitting the report without the feed would make
	// "absent" ambiguous, which is exactly what the pointer exists to
	// prevent — so a requested feed that could not be fetched fails the
	// run instead of quietly rewriting what absent means.
	//
	// --public-only needs nothing here: FetchEvents switches to
	// /events/public at the fetch layer, so private events are never
	// retrieved rather than retrieved and dropped.
	if req.activity {
		events, err := retryReport(extraFetchTimeout, func(ctx context.Context) ([]github.Event, error) {
			return client.FetchEvents(ctx, stats.Login)
		})
		if err != nil {
			return err
		}
		report.AttachEvents(&rep, events)
	}

	// The inbox follows the feed's rules, for the feed's reasons: its own
	// deadline, and a failure that fails the run rather than reading as
	// "absent". No login to pass — the endpoint is the caller's own inbox,
	// which is why parseArgs refuses --inbox beside a username.
	//
	// --public-only is applied by AttachInbox, not at the fetch: there is
	// no public form of /notifications, so private threads are fetched and
	// dropped, the way the TUI's Inbox tab drops them at render time.
	if req.inbox {
		items, err := retryReport(extraFetchTimeout, client.FetchNotifications)
		if err != nil {
			return inboxError(err)
		}
		report.AttachInbox(&rep, items)
	}

	// Last, so the counts cover every request the run made (#140).
	report.AttachOwnTraffic(&rep, client.OwnTraffic(time.Now()).Session)

	if req.json {
		return report.RenderJSON(w, rep)
	}
	return report.RenderPlain(w, rep)
}

// inboxError adds the one cause of a refused inbox that no other request
// shares: GitHub's notifications endpoint does not accept a fine-grained
// token, whatever permissions it is given. The README recommends one, so
// the likeliest reader of a bare 403 here followed the documentation —
// the TUI's Inbox tab says the same thing (inboxErrorHint, #131).
func inboxError(err error) error {
	var fe *github.FetchError
	if errors.As(err, &fe) && fe.Reason == github.ReasonAuthScope {
		return fmt.Errorf("%w: GitHub's notifications endpoint needs a classic "+
			"personal access token, or gh's own, with the notifications or repo "+
			"scope; a fine-grained token cannot read it", err)
	}
	return err
}

// parseArgs walks the CLI tokens once, consuming next-arg values for
// two-arg flags (--refresh DURATION, --config PATH).
//
// Returns (userLogin, configPath, cli, shouldContinue). shouldContinue
// is false when --version / --help has already produced output.
func parseArgs(args []string) (string, string, cliOverrides, bool) {
	var (
		userLogin  string
		configPath string
		cli        cliOverrides
	)

	// nextValue consumes args[i+1] as the value for a two-arg flag.
	// Mutates i via pointer so the caller's loop advances past the
	// consumed token.
	nextValue := func(i *int, flag string) string {
		*i++
		if *i >= len(args) {
			fmt.Fprintf(os.Stderr,
				"octoscope: %s needs a value\nRun with --help for usage.\n", flag)
			os.Exit(2)
		}
		return args[*i]
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--version" || arg == "-v":
			fmt.Println("octoscope", version)
			return "", "", cli, false
		case arg == "--help" || arg == "-h":
			printHelp()
			return "", "", cli, false
		case arg == "--public-only":
			t := true
			cli.publicOnly = &t
		case arg == "--compact":
			t := true
			cli.compact = &t
		case arg == "--no-sponsor":
			t := true
			cli.noSponsor = &t
		case arg == "--no-color":
			t := true
			cli.noColor = &t
		case arg == "--plain":
			cli.plain = true
		case arg == "--json":
			cli.json = true
		case arg == "--activity":
			cli.activity = true
		case arg == "--inbox":
			cli.inbox = true
		case arg == "--scan":
			cli.scan = true
		case arg == "--refresh":
			raw := nextValue(&i, "--refresh")
			d, err := time.ParseDuration(raw)
			if err != nil {
				fmt.Fprintf(os.Stderr,
					"octoscope: invalid --refresh %q: %v\n"+
						"Use Go duration syntax: 30s, 1m, 5m, 1h.\n",
					raw, err)
				os.Exit(2)
			}
			// Floor it through the shared normaliser so --refresh 0s /
			// -5m / 1ns can't busy-loop the fetch.
			nd := config.NormalizeInterval(d)
			cli.refresh = &nd
		case arg == "--config":
			configPath = nextValue(&i, "--config")
		case arg == "--theme":
			t := nextValue(&i, "--theme")
			// "--theme list" is a run mode (print palettes + exit), not a
			// theme selection — "list" is not a valid palette name anyway.
			// A real name after an earlier "--theme list" overrides it:
			// last --theme wins, and list is a mode rather than a value.
			if t == "list" {
				cli.themeList = true
			} else {
				cli.theme = &t
				cli.themeList = false
			}
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(os.Stderr,
				"octoscope: unknown flag: %s\nRun with --help for usage.\n", arg)
			os.Exit(2)
		case userLogin == "":
			userLogin = arg
		default:
			fmt.Fprintf(os.Stderr,
				"octoscope: unexpected extra argument: %s\n"+
					"Only one username can be passed at a time.\n", arg)
			os.Exit(2)
		}
	}
	if cli.plain && cli.json {
		fmt.Fprintln(os.Stderr,
			"octoscope: --plain and --json are mutually exclusive")
		os.Exit(2)
	}
	// --activity and --inbox only shape the non-interactive report; the
	// TUI always has both tabs. Passing either alone is a request the run
	// cannot honour, and a flag that silently does nothing is worse than a
	// usage error — the user would conclude the feed or inbox is empty.
	if reportFlagWithoutOutputMode(cli.activity, cli.plain, cli.json) {
		fmt.Fprintln(os.Stderr,
			"octoscope: --activity needs --plain or --json (the TUI always shows the Activity tab)")
		os.Exit(2)
	}
	if reportFlagWithoutOutputMode(cli.inbox, cli.plain, cli.json) {
		fmt.Fprintln(os.Stderr,
			"octoscope: --inbox needs --plain or --json (the TUI always shows the Inbox tab)")
		os.Exit(2)
	}
	// /notifications has no login parameter: it answers with the token's
	// own inbox whoever the dashboard is about, so beside a username the
	// report would print the caller's notifications under somebody else's
	// name. The TUI gates its tab on viewer mode for the same reason.
	if cli.inbox && userLogin != "" {
		fmt.Fprintln(os.Stderr,
			"octoscope: --inbox shows your own inbox and cannot be combined with a username")
		os.Exit(2)
	}
	// --theme list is its own print-and-exit run mode; combining it with a
	// non-interactive output mode is ambiguous (which one wins?), so reject
	// it rather than silently taking one path.
	// --scan is its own report: a username has no repositories of yours
	// to sweep, the feed and the inbox belong to the dashboard report,
	// and --theme list is another print-and-exit mode.
	if cli.scan && userLogin != "" {
		fmt.Fprintln(os.Stderr,
			"octoscope: --scan sweeps your own repositories and cannot be combined with a username")
		os.Exit(2)
	}
	if cli.scan && (cli.activity || cli.inbox) {
		fmt.Fprintln(os.Stderr,
			"octoscope: --scan prints its own report; --activity and --inbox belong to --plain / --json")
		os.Exit(2)
	}
	if cli.scan && cli.themeList {
		fmt.Fprintln(os.Stderr,
			"octoscope: --scan cannot be combined with --theme list")
		os.Exit(2)
	}
	if cli.themeList && (cli.plain || cli.json) {
		fmt.Fprintln(os.Stderr,
			"octoscope: --theme list cannot be combined with --plain or --json")
		os.Exit(2)
	}
	return userLogin, configPath, cli, true
}

// validateViewPrefKey exits with a usage error when a view-preference
// config key holds a value the UI layer doesn't recognise. Empty means
// "not set, keep the built-in default" and always passes.
func validateViewPrefKey(name, value string, valid func(string) bool, keys func() []string) {
	if value == "" || valid(value) {
		return
	}
	fmt.Fprintf(os.Stderr,
		"octoscope: unknown %s %q (valid: %s)\n",
		name, value, strings.Join(keys(), ", "))
	os.Exit(2)
}

// reportFlagWithoutOutputMode reports whether a report-only flag
// (--activity, --inbox) was passed with neither output mode, which is the
// one combination that cannot be honoured. Pure and separate from the
// os.Exit at the call site so the decision itself is testable — the same
// split noColorActive uses below.
func reportFlagWithoutOutputMode(set, plain, json bool) bool {
	return set && !plain && !json
}

// noColorActive resolves whether colour output should be suppressed for
// this run. flagSet is true when --no-color was passed; env is the raw
// value of the NO_COLOR environment variable. Following the no-color.org
// convention, NO_COLOR counts only when present and non-empty (its value
// is irrelevant — "0" still disables colour), so an explicit NO_COLOR=""
// does NOT trigger it. The --no-color flag triggers it regardless.
func noColorActive(flagSet bool, env string) bool {
	return flagSet || env != ""
}

func printHelp() {
	fmt.Println(`octoscope — a terminal dashboard for your GitHub account

Usage:
    octoscope                Show the authenticated user's dashboard
    octoscope <username>     Show the public dashboard for any GitHub user

Flags:
    --refresh DURATION       Auto-refresh interval, Go duration syntax
                             (e.g. 30s, 1m, 5m, 1h). Default: 1m.
    --compact                Use the dense card layout in the Overview tab
                             (smaller cards, abbreviated labels)
    --public-only            Hide private repos/PRs/issues from the lists
                             (safe for screenshots and demos; global
                             counters like PRs Authored stay complete)
    --no-sponsor             Skip the sponsor splash for this run (set
                             show_sponsor = false in the config to opt
                             out permanently)
    --config PATH            Read config from PATH instead of the default
                             ~/.config/octoscope/config.toml
    --theme NAME             Visual theme. Built-in: octoscope (default),
                             high-contrast, terminal, monochrome,
                             stranger-things, phosphor, amber, christmas.
                             Use --theme list to preview them and exit.
                             christmas is seasonal: from 16 November to
                             11 January it stands in for the default
                             theme by itself. Naming a theme here, the
                             default included, keeps it out of that run;
                             an accent_color of your own or
                             seasonal_theme = false keeps it out for good.
    --no-color               Force the zero-chroma monochrome theme,
                             overriding --theme / config. Also honoured
                             via the NO_COLOR environment variable
                             (https://no-color.org). Does not alter the
                             theme saved in your config file.
    --plain                  Print a static, human-readable summary and
                             exit (no TUI). For quick checks and shells.
    --json                   Print the dashboard as JSON and exit (no
                             TUI). Stable, documented schema — pipe it
                             into jq, cron jobs, status-lines. Mutually
                             exclusive with --plain.
    --activity               Include the recent-activity feed in the
                             --plain / --json report. Opt-in: it costs one
                             extra API request, so runs that only want the
                             counters don't pay for it.
    --inbox                  Include your unread notification inbox in the
                             --plain / --json report. Opt-in, like
                             --activity. Your own inbox only (no username
                             argument), and it needs a classic token.
    --scan                   Sweep the default branch of every repository
                             the dashboard lists (yours and the watched
                             ones) with the supply-chain scan, print the
                             report and exit. Plain text, or JSON with
                             --json. Honours --public-only.
    -v, --version            Print version
    -h, --help               Print this help

Configuration:
    octoscope reads ~/.config/octoscope/config.toml (or
    $XDG_CONFIG_HOME/octoscope/config.toml when set) on startup. All
    keys are optional; CLI flags override file values. See the README
    for the full key list and an example file.

Authentication:
    octoscope reads the $GITHUB_TOKEN environment variable first, and
    falls back to 'gh auth token' if the GitHub CLI is installed and
    authenticated. Without either, calls go unauthenticated (60 req/h)
    and a username must be passed on the command line.

Examples:
    octoscope                       # your dashboard (token required)
    octoscope torvalds              # any public profile (token optional)
    octoscope --refresh 30s         # auto-refresh every 30 seconds
    octoscope --compact             # dense layout for narrow terminals
    octoscope --public-only         # screenshot-safe (hides private items)
    octoscope --no-color            # force monochrome (or set NO_COLOR=1)
    octoscope --plain               # static text summary, no TUI
    octoscope --json | jq .social   # machine-readable, pipe into jq
    octoscope --json --activity     # ... including the recent-activity feed
    octoscope --plain --inbox       # ... or your unread notifications
    octoscope --scan                # is anything of mine compromised?

Key bindings (while running):
    r         refresh now
    1-6       jump to tab (Overview, Repos, PRs, Issues, Activity, What's new)
    tab       next tab   (shift+tab for previous)
    s         cycle sort column (Repos / PRs / Issues)
    /         filter list by substring
    enter     open the drill-in detail for the selected row
    o         open the selected repo / PR / issue in your browser
    ,         open the in-app settings panel
    ?         keyboard-shortcut overlay
    q         quit
    ctrl+c    quit`)
}
