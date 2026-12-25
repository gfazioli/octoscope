package ui

import (
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
)

// whatsNewItem is a single highlight line: a short bold title and an
// optional wrapped description.
type whatsNewItem struct {
	title string
	desc  string
}

// whatsNewEntry is the bundled "What's new" content for one release.
type whatsNewEntry struct {
	headline string
	items    []whatsNewItem
}

// whatsNew maps a version (matching main.version, no leading "v") to its
// bundled highlights. The What's new tab shows ONLY the running
// version's entry — if the running version isn't here (a dev build, or
// a release where this wasn't updated) the tab falls back to a link.
//
// RELEASE CHECKLIST: add an entry for each new version here, mirroring
// the GitHub release notes' headline points. Keep it short — 3-5 lines.
var whatsNew030 = whatsNewEntry{
	headline: "\"Not checked\" stops looking like \"fine\".",
	items: []whatsNewItem{
		{
			title: "When it is GitHub, octoscope says so",
			desc:  "An outage on GitHub's side looks exactly like octoscope being broken. It now asks GitHub's own status page and tells you which it is. Silent while GitHub is healthy — and silent if the status page cannot be reached, because a clean bill of health it has not verified is worse than none.",
		},
		{
			title: "The scan says how wide its window was",
			desc:  "The scan runs when you ask it to, not on a schedule, so \"nothing changed since the last scan\" means very different things four minutes apart and four weeks apart. The report now states the span, and a repository where nothing changed says it too.",
		},
		{
			title: "A chain it cannot follow is said out loud",
			desc:  "A uses: into another repository is now always disclosed, not only where an outsider could reach the caller. A cross-repository call that renders like a chain which ended safely is the one collapse this axis exists to prevent. Still a note, never a score.",
		},
		{
			title: "A file that changes back is recognised",
			desc:  "octoscope keeps every distinct version it has seen at a path, so A to B and back to A reports the return. No expiry: a fixed lookback is a published waiting time. It says observed, never was here — an on-demand scan cannot know what stood there while nobody was looking.",
		},
	},
}

var whatsNew031 = whatsNewEntry{
	headline: "octoscope installs where you already are.",
	items: []whatsNewItem{
		{
			title: "Install it without leaving gh",
			desc:  "`gh extension install gfazioli/gh-octoscope`, then `gh octoscope`. The same binary from the same release — it lives under a second repository name only because gh derives an extension's name from the repository and refuses anything not prefixed gh-.",
		},
		{
			title: "A container, for the scriptable half",
			desc:  "`docker run --rm -e GITHUB_TOKEN ghcr.io/gfazioli/octoscope:latest --json`. Multi-arch, around 7 MB, unprivileged. Deliberately not the dashboard: a TUI in a container has nothing attached to read it, while --json fetches once, prints and exits.",
		},
		{
			title: "Bare binaries, next to the archives",
			desc:  "Every release now also carries the executable on its own, named for its platform, for a curl in a CI step or a Docker stage — the places where unpacking an archive is the awkward part.",
		},
		{
			title: "Windows is tested, at last",
			desc:  "The Windows binary had shipped in every release without CI ever building it natively, running its tests, or starting it once. It now does all three on every push. The three packages that branch on the operating system had no tests at all; they do now.",
		},
	},
}

var whatsNew032 = whatsNewEntry{
	headline: "A column that had to be measured before it could exist.",
	items: []whatsNewItem{
		{
			title: "Commits by you, per repo, last year",
			desc:  "Flip Commit counts in the settings panel (,) — or set commit_counts = true — and the Repos tab gains a commits column with its own sort — which of your repositories you actually commit to most, in one ordering across the list. Off by default: it is the one column that costs a query of its own on every refresh.",
		},
		{
			title: "Why it is opt-in, in numbers",
			desc:  "Asked for inline on the list query, this field pushed it past GitHub's 10-second limit three times in five on a 91-repo account. In a query of its own it takes 4–6 seconds. So it runs alone, pages at 50, and if it ever times out you lose the column for one refresh, not the dashboard.",
		},
	},
}

var whatsNew033 = whatsNewEntry{
	headline: "The part of a pull request nobody reads line by line.",
	items: []whatsNewItem{
		{
			title: "A dependency that starts running code at install",
			desc:  "The scan now reads your npm lockfile and compares the subset of dependencies that execute code at install time. One that did not and now does is a finding. The same version shipping different content is a stronger one — no upgrade explains it. An ordinary bump scores nothing.",
		},
		{
			title: "Why the subset, and not the lockfile",
			desc:  "Over the last 20 lockfile revisions of axios, npm/cli and undici — 57 in all — the file churned constantly and the install-script subset moved twice. The same version was never republished once. That measured base rate is what lets the sharp case carry weight instead of teaching you to skip it.",
		},
		{
			title: "It says what it could not compare",
			desc:  "npm only, and the report tells you so. A pnpm or Yarn lockfile, no lockfile at all, one too large to read, a schema nobody has measured — each gets its own line saying your dependency surface was not compared. Silence would look exactly like nothing running code at install.",
		},
	},
}

var whatsNew043 = whatsNewEntry{
	headline: "When the network trips, the right thing gets the blame.",
	items: []whatsNewItem{
		{
			title: "A proxy that says no is named",
			desc:  "Behind an HTTP proxy that answered 502, octoscope said \"GitHub had a hiccup\" and tried again. GitHub had never been asked. The screen now names the proxy and the status it answered, 502 and 407 alike, and no longer retries on the spot what the proxy would refuse again.",
		},
		{
			title: "A dropped request is not a rejected token",
			desc:  "When GitHub drops a request mid-flight, the error carries the number of the stream it was on. On number 401 octoscope would have read a rejected token, taken the dashboard down and asked you for a new one. A status code now counts only where it is one, so a drop is retried like any other blip.",
		},
		{
			title: "Repositories arrive in smaller pages",
			desc:  "On a large account, 100 repositories at a time took about 7 of the 10 seconds GitHub gives a request, and one request in 30 ran out and had to start over. They come 50 at a time now: half the time each, and the whole refresh takes what it did. Accounts with more than about 420 repositories, forks aside, load now; before, they never did.",
		},
	},
}

var whatsNew0421 = whatsNewEntry{
	headline: "Release tags in full, and headers over their columns.",
	items: append([]whatsNewItem{
		{
			title: "The Release column uses the room you have",
			desc:  "The Repos tab cut every release to 14 cells, so even v0.42.0 read v0.4…. The column now widens to the longest release on screen when the terminal has room, and keeps its 14 cells when it has not.",
		},
		{
			title: "Headers over their columns, whatever the sort",
			desc:  "Sorted by CI or by Commits, or by name with only short names on screen, the Repos tab pushed every header after the sorted one up to two cells right of its values. The sorted column now makes room for its arrow.",
		},
		{
			title: "Thanks, @tbaschak",
			desc:  "The wider Release column came in as pull request #284.",
		},
	}, carriedFrom("0.42.0", whatsNew042.items[:2])...),
}

var whatsNew042 = whatsNewEntry{
	headline: "It notices when GitHub fails its own requests.",
	items: []whatsNewItem{
		{
			title: "GitHub failing your requests, as a count",
			desc:  "When GitHub fails two or more of octoscope's own requests within ten minutes — a fast server error, a connection GitHub reset, a secondary rate limit — a line under the banner says so, with the numbers: GitHub answered 3 of your last 41 requests with a server error in the last 5 min. Often before GitHub's status page has posted anything.",
		},
		{
			title: "The status page, asked at that moment",
			desc:  "While that line is on, unless check_service_status is off, octoscope asks GitHub's status page whether it reports the trouble, and says so when it does not — never that GitHub is fine. On the error screen, after a server error, the note starts with Not your connection.",
		},
		{
			title: "Left out on purpose",
			desc:  "A 502 at the gateway's 10-second clock is usually the weight of the query on a large account, the hourly rate limit is your own budget, and a request with no answer says nothing about GitHub. None of them counts.",
		},
		{
			title: "In --plain and --json too",
			desc:  "--json carries the run's counts in own_traffic; --plain ends with one line when GitHub failed any of the run's requests, and with nothing when it failed none.",
		},
	},
}

var whatsNew0413 = whatsNewEntry{
	headline: "Keys act on the row you see, after a list gets shorter.",
	items: append([]whatsNewItem{
		{
			title: "enter opens the highlighted row after a refresh",
			desc:  "When a refresh left a list shorter — a pull request merged, review requests answered, an issue closed — or p hid private rows, the Repos, PRs, Issues and Gists tabs still drew the last row as selected, but enter, o, c and P did nothing until you moved the cursor. They act on that row now.",
		},
	}, carriedFrom("0.41.2", whatsNew0412.items[:1])...),
}

// whatsNew0413Christmas is 0.41.3's entry while the christmas theme is in
// season: the theme, and then 0.41.3's own fix, which the season must not
// hide. 0.41.2's carried fix stays out of it, as 0.41.1's did from
// 0.41.2's: with it the entry renders 47 lines of the tab's 48
// (TestWhatsNewEntriesStayShort), one edit away from over.
var whatsNew0413Christmas = whatsNewEntry{
	headline: whatsNew041Christmas.headline,
	items:    append(append([]whatsNewItem{}, whatsNew041Christmas.items[:3]...), whatsNew0413.items[0]),
}

var whatsNew0412 = whatsNewEntry{
	headline: "A refused search costs one line, not the dashboard.",
	items: append([]whatsNewItem{
		{
			title: "A refused review search no longer fails the dashboard",
			desc:  "If GitHub refused the search for pull requests awaiting your review, the whole dashboard failed with it, and a permission refusal could even drop the one already on screen. Now the PRs tab says in one line that it couldn't ask, and everything else loads. --json marks it with review_requests_unavailable.",
		},
	}, carriedFrom("0.41.1", whatsNew0411.items[:2])...),
}

// whatsNew0412Christmas is 0.41.2's entry while the christmas theme 0.41.0
// shipped is in season: the theme, and then 0.41.2's own fix, which the
// season must not hide. 0.41.1's two stay out of it: with them the entry
// is over the tab's line budget (TestWhatsNewEntriesStayShort).
var whatsNew0412Christmas = whatsNewEntry{
	headline: whatsNew041Christmas.headline,
	items:    append(append([]whatsNewItem{}, whatsNew041Christmas.items[:3]...), whatsNew0412.items[0]),
}

// carriedFrom returns an earlier release's items, each marked with the
// version it shipped in: the tab shows only the running version, so a
// patch carries the fixes of the one before it for whoever skips it.
func carriedFrom(version string, items []whatsNewItem) []whatsNewItem {
	out := make([]whatsNewItem, len(items))
	for i, it := range items {
		out[i] = whatsNewItem{title: it.title, desc: "Since " + version + ": " + it.desc}
	}
	return out
}

var whatsNew0411 = whatsNewEntry{
	headline: "A flag stays a flag, and q quits before the dashboard too.",
	items: []whatsNewItem{
		{
			title: "A flag is for the run it is given to",
			desc:  "--theme, --refresh, --compact, --public-only and --no-sponsor were written to your config file by the next save about anything else: pin a repository after --theme amber, and amber was your theme. They are no longer saved. A setting you change in the panel, or with p, still is.",
		},
		{
			title: "q quits on the launch screen",
			desc:  "Before the first dashboard, , opened the settings panel and / a filter box, neither of them on screen, and the next q went to them. Until there is a dashboard the launch screen now takes q, ? and %, and a tab chosen ahead, which is where the dashboard opens.",
		},
		{
			title: "r and q work on the error screen",
			desc:  "Since 0.41.0: with a menu, a drill-in, the settings panel or a filter box left open underneath, the error screen's r retry and q quit went to something you could not see. They reach the error screen now.",
		},
	},
}

// whatsNew0411Christmas is 0.41.1's entry while its christmas theme is in
// season: the theme, as 0.41.0 told it, and then this patch's own two
// fixes, which the season must not hide from someone running the patch.
var whatsNew0411Christmas = whatsNewEntry{
	headline: whatsNew041Christmas.headline,
	items:    append(append([]whatsNewItem{}, whatsNew041Christmas.items[:3]...), whatsNew0411.items[:2]...),
}

var whatsNew041 = whatsNewEntry{
	headline: "The error screen's keys do what they say.",
	items: []whatsNewItem{
		{
			title: "r and q work on the error screen",
			desc:  "With a menu, a drill-in, the settings panel or a filter box left open underneath, the error screen's r retry and q quit went to something you could not see. They reach the error screen now.",
		},
		{
			title: "Nothing else types into what you cannot see",
			desc:  "On that screen every other key now does nothing, and whatever was open underneath waits, untouched, for the dashboard to come back.",
		},
	},
}

// whatsNew041Christmas is 0.41.0's entry from the day its christmas
// theme is in season (whatsNewInSeason).
var whatsNew041Christmas = whatsNewEntry{
	headline: "It dresses up for the holidays.",
	items: []whatsNewItem{
		{
			title: "A christmas theme, on by itself",
			desc:  "From 16 November to 11 January the christmas theme stands in for the default one: Santa red, candle gold, pine-green borders. It never replaces a theme or an accent you chose, and it is never saved as your theme.",
		},
		{
			title: "Lights, snow and a Santa octopus",
			desc:  "A string of lights and falling snow beside the banner, a candy-cane banner frame, and the octopus in Santa's trim. They move on the clock the footer already runs on, so nothing extra runs at rest.",
		},
		{
			title: "Turn it off, or keep it all year",
			desc:  "seasonal_theme = false in the config, or the Seasonal theme row in settings (,), keeps the default all year. --theme christmas wears it on any day; --theme octoscope keeps the season out of one run.",
		},
		{
			title: "r and q work on the error screen",
			desc:  "With a menu, a drill-in, the settings panel or a filter box left open underneath, the error screen's r retry and q quit went to something you could not see. They reach the error screen now.",
		},
	},
}

var whatsNew040 = whatsNewEntry{
	headline: "Archived repositories stop counting as work.",
	items: []whatsNewItem{
		{
			title: "Open issues and PRs, without the archive",
			desc:  "Open Issues (own) and Open PRs (own) leave archived repositories out: GitHub makes their issues and PRs read-only, so nothing there is waiting on you. Stars, forks received and the repository count still include them.",
		},
		{
			title: "An Archived tag",
			desc:  "Archived repositories carry a muted Archived tag in the Repos tab and in Top repositories. The PRs open and CI broken work filters skip them; stale 90d still finds them. --json marks each repository archived too.",
		},
		{
			title: "Thanks, @soulchainer",
			desc:  "The first pull request from the community: proposed in #247 and written in #250.",
		},
	},
}

var whatsNew039 = whatsNewEntry{
	headline: "It opens on your last dashboard, not on a spinner.",
	items: []whatsNewItem{
		{
			title: "The last dashboard, at once",
			desc:  "Launch and the dashboard you saw last is already there, marked cached 3h ago · refreshing… in the footer until the live numbers land, about ten seconds later on a busy account. The switch pulses nothing and notifies nothing: those mean a change seen while you were watching.",
		},
		{
			title: "Offline, it stays up",
			desc:  "With no network the snapshot stays on screen and the footer says offline · retrying · cached 3h ago. A failed refresh mid-session no longer wipes the dashboard either: until now any failure replaced it with the error screen.",
		},
		{
			title: "A cache with rules",
			desc:  "The last successful fetch, a launch's starting point for a week at most, only on the octoscope version that wrote it, only for the same token and account, in a file only you can read. Never under --public-only, never for --json, --plain or --scan. dashboard_cache = false turns it off and deletes it.",
		},
	},
}

var whatsNew038 = whatsNewEntry{
	headline: "Is anything of mine compromised? One command asks.",
	items: []whatsNewItem{
		{
			title: "octoscope --scan sweeps every repository",
			desc:  "The supply-chain scan on the default branch of every repository you own or watch, organisations' included, then a report: about fifteen seconds for seventy. Text, or JSON with --json. One it cannot read is listed as not scanned, with why, never counted clean. Deep all-branch scans stay in the dashboard.",
		},
		{
			title: "Traffic and Dependabot alerts in the repo drill-in",
			desc:  "Views and clones over 14 days, and the open Dependabot alerts by severity with the fix if one exists, where GitHub shows them to you. Elsewhere the sections are absent; where your token is what falls short, they say so.",
		},
		{
			title: "Stacked pull requests, layer by layer",
			desc:  "A PR that is a layer of a stack shows its layers in the drill-in, each with its state, and carries 2/4 ahead of its title in the PRs tab. Read-only, and a stack GitHub cannot answer for costs only the marker, never the dashboard.",
		},
		{
			title: "A workflow's own commits stop reading as forged",
			desc:  "An unsigned github-actions[bot] commit is what any workflow pushing with git produces. The scan now scores that identity when such commits recently changed a file that can run code, beside an anomalous payload, or when it cannot tell; otherwise it is a note, and the table says unsigned bot.",
		},
		{
			title: "Scripts ride out a 502",
			desc:  "--json and --plain retry a transient GitHub server error as the dashboard does, three attempts in all. Built on Go 1.26.9 for GO-2026-6617.",
		},
	},
}

var whatsNew037 = whatsNewEntry{
	headline: "Your inbox reaches your scripts too.",
	items: []whatsNewItem{
		{
			title: "Unread notifications in --json and --plain",
			desc:  "--inbox adds the Inbox tab's page to both outputs: up to 50 unread threads, newest first, each with GitHub's own reason and type. Like --activity it is opt-in, and absent when nobody asked for it, so an empty inbox reads as [] and never as a missing feature.",
		},
		{
			title: "A flag of its own, because it fails on its own",
			desc:  "GitHub's notifications endpoint refuses a fine-grained token whatever its permissions, so --inbox is kept apart from --activity, and a refusal names the token type instead of a bare 403. It is always your own inbox: beside a username it is a usage error, not your notifications printed under somebody else's name. --public-only leaves out private repositories' threads.",
		},
	},
}

var whatsNew036 = whatsNewEntry{
	headline: "Someone to wait with, and a scan that stops mixing branches.",
	items: []whatsNewItem{
		{
			title: "An octopus keeps you company while the first fetch runs",
			desc:  "Every screen before the dashboard — loading, the sponsor splash, help, a first-fetch error — now opens with a small octopus and its periscope, drawn in block characters. While your data loads it looks around, turns its periscope with its eyes, blinks and curls its tentacles, and the splash now says it is loading too. Once the dashboard is up, a smaller one stays beside the banner when the window is wide enough, facing ahead, and looks around again whenever a refresh runs — yours or the automatic one. Both take your theme's colours, monochromatic themes and NO_COLOR draw them as a one-colour silhouette, and they add no delay: they move with the spinner and stop with it.",
		},
		{
			title: "A workflow on a topic branch is not reachable from outside",
			desc:  "The capability axis scored a privileged workflow's outsider triggers on every branch it found the file on. GitHub starts those events only from the default branch — pull_request_target included, on github.com — so a copy sitting on another branch no longer counts. Repositories with long-lived branches can score lower: that is the correction, not a lost signal.",
		},
		{
			title: "A trigger and a secret must share a branch",
			desc:  "A trigger found in one branch's copy of a workflow was scored together with a secret or a write grant found in another branch's copy of the same file, which could turn two harmless files into a score of 3. Each branch's copy is judged on its own now.",
		},
		{
			title: "Your own refresh moves the automatic one",
			desc:  "Pressing r now resets the automatic timer: the next automatic refresh counts from yours, not from the one before it.",
		},
	},
}

var whatsNew035 = whatsNewEntry{
	headline: "Your activity reaches your scripts, and arrives in order.",
	items: []whatsNewItem{
		{
			title: "Recent activity in --json and --plain",
			desc:  "The scriptable half could report on your repositories and never on what you did with them. --activity adds the event feed to both outputs, the same fields the TUI renders. When it is not asked for, recent_activity is absent rather than empty — so a consumer can tell \"not fetched\" from \"nothing happened\".",
		},
		{
			title: "The feed was never in chronological order",
			desc:  "Found while wiring the above, and true the whole time: 27 of 99 adjacent events came back out of sequence, then 28, then 25, in three independent feeds. The responses we measured interleaved two ranges of event id, and the code trusted the order it was given. Sorted where events are parsed, so the TUI and the report are both fixed at once.",
		},
		{
			title: "A trigger counts only if the repo lets it reach outsiders",
			desc:  "issues, discussion, discussion_comment and fork carry untrusted input — but only where the repository lets them. A workflow reacting to discussions on a repo with discussions disabled is not an exposure, nor issues on a repo only collaborators may open one on, and four flags the existing query already pays for now say so. The axis also stopped going quiet on private and internal repositories, where a read-access user is exactly the supplier it worries about.",
		},
		{
			title: "An unnotarized macOS build cannot reach you any more",
			desc:  "goreleaser logs \"notarize timeout\" and carries on, so an unnotarized binary could ship behind a green build — and the job that caught it ran after publishing, which makes a silent failure loud without preventing it. The release is a draft now: signature, hardened runtime and ticket are checked against what was uploaded, and only then does it go public and the cask move.",
		},
	},
}

var whatsNew034 = whatsNewEntry{
	headline: "The scan stops reporting things you did not do.",
	items: []whatsNewItem{
		{
			title: "Moving a package is not a package that started running code",
			desc:  "A workspace was keyed by where it lives, so renaming packages/cli to apps/cli read as one dependency beginning to execute code at install and another stopping. It is keyed by its name now — and the baseline records which key format it holds, so upgrading to this version is not itself reported as a change. That costs one scan.",
		},
		{
			title: "Big monorepo lockfiles are compared again",
			desc:  "The lockfile read shared the 1.5 MiB cap that bounds obfuscation analysis — a different question. It has its own 4 MiB ceiling now, measured against thirteen real lockfiles: two were above the old one. The axis was weakest exactly where it would have paid most.",
		},
		{
			title: "The same scan reads the same twice",
			desc:  "Two findings of equal weight on one path came out in whatever order Go's map iteration produced. The report is meant to be run twice and compared by eye, so that order is decided now rather than inherited.",
		},
		{
			title: "Homebrew installs a cask, and the binaries are signed",
			desc:  "goreleaser deprecated the formula generator, and a cask serves Linux Homebrew as well as macOS. Its download carries a quarantine flag, which Gatekeeper refuses on the ad-hoc signature Go gives every binary — 0.34.0 shipped that way and was killed at launch. The macOS builds carry a Developer ID and an Apple notarization now, so a .tar.gz from the Releases page runs too; the cask keeps clearing the flag, for a first run with no network. Coming from the formula, the one-time move is: brew uninstall octoscope, then brew install --cask gfazioli/tap/octoscope.",
		},
	},
}

var whatsNew = map[string]whatsNewEntry{
	// 0.34.1 shows 0.34.0's highlights, on the 0.31.1 precedent. The tab
	// renders only the running version, and this patch is a packaging fix —
	// the cask's binary was killed by Gatekeeper on macOS — with nothing a
	// reader of this tab would act on beyond having upgraded. 0.36.1 does the
	// same for 0.36.0: its one change is this tab fitting a narrow terminal.
	"0.43.0": whatsNew043,
	"0.42.1": whatsNew0421,
	"0.42.0": whatsNew042,
	"0.41.3": whatsNew0413,
	"0.41.2": whatsNew0412,
	"0.41.1": whatsNew0411,
	"0.41.0": whatsNew041,
	"0.40.0": whatsNew040,
	"0.39.0": whatsNew039,
	"0.38.0": whatsNew038,
	"0.37.0": whatsNew037,
	"0.36.1": whatsNew036,
	"0.36.0": whatsNew036,
	"0.35.0": whatsNew035,
	"0.34.3": whatsNew034,
	"0.34.2": whatsNew034,
	"0.34.1": whatsNew034,
	"0.34.0": whatsNew034,
	"0.33.0": whatsNew033,
	"0.32.0": whatsNew032,
	// 0.31.1 shows 0.31.0's highlights, on the 0.30.1 precedent below.
	// The tab renders only the running version, and this patch is a
	// maintenance fix — the number the binary reported came from a
	// const the release ldflag could not patch — with nothing a reader
	// of this tab would act on.
	"0.31.1": whatsNew031,
	"0.31.0": whatsNew031,
	// 0.30.1 shows 0.30.0's highlights, deliberately. The tab renders
	// only the running version's entry, so anyone upgrading straight from
	// 0.29.0 lands on the patch and would otherwise never learn what the
	// release was about. The patch's own fix is a display bug in this very
	// tab — the tab rendering correctly is the evidence.
	"0.30.1": whatsNew030,
	"0.30.0": whatsNew030,
	"0.29.0": {
		headline: "The things you still opened a browser for.",
		items: []whatsNewItem{
			{
				title: "Gists, with the code in them",
				desc:  "Your gists, newest first — and enter opens the file contents, syntax-highlighted, because a gist is a snippet and reading it is the point. c copies the code rather than the link. An untitled gist is listed by its first filename instead of its hash, and --public-only never asks for the secret ones, so not even the count says how many exist.",
			},
			{
				title: "Activity has a second half: what you actually did",
				desc:  "←/→ switches the heatmap for a feed — pushes, pull requests, reviews, issues, releases, across every repository at once. Review and comment traffic on one subject folds into a single row with a count, so a heavily-reviewed pull request no longer buries the week; anything that changed state, an approval included, always keeps its own line. It says the span it actually covers rather than implying it is a history.",
			},
			{
				title: "Who funds your work, and who you fund",
				desc:  "Sponsors received and given, by name, with GitHub's own monthly estimate for your own account. There is no tier, date or amount, and no way to tell a public sponsor from a private one — all of that needs a scope octoscope will not ask you for — so --public-only drops the section rather than guessing which names are safe to draw.",
			},
			{
				title: "Your real GitHub inbox",
				desc:  "Mentions, review requests, assignments, subscriptions and CI activity, unread and newest first — GitHub does not return them in time order, so octoscope sorts them. s cuts through the noise: three quarters of an inbox is usually a workflow reporting success. Read-only like everything else, so enter takes you to the thread and GitHub marks it read. It needs a classic token, which is GitHub's constraint rather than ours, and the tab says so.",
			},
		},
	},
	"0.28.0": {
		headline: "The capability axis stops taking a workflow at its word.",
		items: []whatsNewItem{
			{
				title: "Reusable-workflow chains are followed",
				desc:  "A fork-triggered workflow that holds nothing, calling one that reads a secret, used to be two innocent files. It is one path to your secrets, and the scan now reads it as one — naming the trigger and the caller that carries it in. Power travels the other way: a called workflow holds what its caller granted, not what it declares, so a callee whose caller hands over nothing is no longer credited with anything.",
			},
			{
				title: "The permission a workflow never mentions",
				desc:  "A workflow that declares no permissions runs with your repository's default, which an owner can widen to read/write — so the file can hold write access it never names. octoscope now reads that setting and joins it to the file. Where it cannot, the report says so instead of quietly deciding the workflow holds nothing.",
			},
			{
				title: "Secrets found by structure, and two more untrusted triggers",
				desc:  "Secret detection now walks parsed YAML rather than matching text, so alternate spellings of secrets: inherit no longer slip past and a commented-out reference no longer counts. The list of events an outsider can cause gained issues — anyone can open one, and the run gets your token and secrets.",
			},
			{
				title: "The evidence is ranked",
				desc:  "The scan report's scored findings now read heaviest first, so what drove the verdict is the first thing you see rather than something to find by comparing every number.",
			},
		},
	},
	"0.27.0": {
		headline: "The integrity scan stops describing, and starts noticing.",
		items: []whatsNewItem{
			{
				title: "What changed since the last scan",
				desc:  "Every scan now records a fingerprint of the repository's auto-execution surface, so the next one reports what moved: a file that auto-executes appeared, an existing one changed, or a branch tip that used to be signed no longer is. It survives renames and re-obfuscation, because a variant still has to appear. The first scan of a repo says so rather than passing for a clean comparison.",
			},
			{
				title: "What a compromise could reach",
				desc:  "Workflow permissions and triggers, self-hosted runners, write deploy keys and off-platform webhooks. Holding power is not a finding — a release workflow with contents:write on a tag push is normal. What scores is power reachable from untrusted input, such as a pull_request_target workflow holding your secrets. Checks needing admin scope fail open, and the report names the ones it could not run.",
			},
			{
				title: "A cross-repo push burst now counts as evidence",
				desc:  "The timing signal that spots a worm fanning out across your repos is wired into the scan at last: recency-gated, and only ever corroborating a repo that already scored. A push burst on its own is a Tuesday.",
			},
		},
	},
	"0.26.0": {
		headline: "Improvements & polish — a batch of long-standing backlog items.",
		items: []whatsNewItem{
			{
				title: "See the whole Checks list",
				desc:  "In a repo or PR drill-in, press c to expand the Checks section past the first 8 rows and back — handy on busy repos that run dozens of checks.",
			},
			{
				title: "Preview themes without guessing",
				desc:  "octoscope --theme list prints all seven palettes with a colour swatch each (names only under NO_COLOR), so you can pick one without trial-and-error.",
			},
			{
				title: "Accent colour & sponsor splash in Settings",
				desc:  "The in-app settings panel (,) now edits accent_color and the sponsor splash toggle too — the last two config keys that were file-only.",
			},
			{
				title: "Honest coverage & clearer empty states",
				desc:  "A partial integrity scan now says so instead of reading as a clean all-clear; the footer stops advertising keys that don't work in modals or while filtering; and a filter that hides every PR/issue tells you how to clear it.",
			},
		},
	},
	"0.25.0": {
		headline: "A red CI dot now tells you what broke.",
		items: []whatsNewItem{
			{
				title: "CI insight in the repo drill-in",
				desc:  "The Repos tab has always shown a CI rollup dot per repository — green, red, amber — and stopped there. Open a repo now (Enter, or space for the action menu) and a Checks section lists the individual checks on the default branch's tip, failures floated to the top so a red job in a twenty-job matrix can't hide behind the passing ones.",
			},
			{
				title: "Each check links to its run",
				desc:  "Check names are OSC 8 terminal hyperlinks straight to the run on GitHub — click them where your terminal supports it, and they stay plain text everywhere else. Only https github.com targets are linked: a third-party CI provider reporting through the Checks API renders as text rather than becoming a one-click trip off-platform.",
			},
		},
	},
	"0.24.2": {
		headline: "A small footer polish.",
		items: []whatsNewItem{
			{
				title: "Context-aware footer hints",
				desc:  "Inside a drill-in (repo, PR or issue detail, or the integrity scan) the bottom bar now advertises only the keys that actually work there — esc back · r refresh · q quit — instead of the list-level tab-switch / public / settings / help hotkeys that the drill-in swallows.",
			},
		},
	},
	"0.24.1": {
		headline: "A reliability & security patch.",
		items: []whatsNewItem{
			{
				title: "Repo drill-in survives a flaky star history",
				desc:  "A failed or restricted star-history fetch — GitHub now gates the stargazers endpoint behind a scoped token — no longer aborts the whole repo detail view. It degrades to just hiding the 12-month sparkline; description, release, commits and issue/PR previews still load.",
			},
			{
				title: "Standard-library security fix",
				desc:  "Built against Go 1.25.12, picking up the crypto/tls fix for GO-2026-5856.",
			},
		},
	},
	"0.24.0": {
		headline: "octoscope outside the TUI — pipe it into your scripts.",
		items: []whatsNewItem{
			{
				title: "Non-interactive --plain and --json",
				desc:  "octoscope --plain prints a static, human-readable summary and exits; --json emits the same data as JSON for piping into jq, cron jobs or a shell status-line. Neither opens the TUI. Both honour --public-only and the usual auth cascade.",
			},
			{
				title: "A stable JSON contract",
				desc:  "The --json output is versioned (schema_version: 1) and documented, so scripts can depend on its shape: fields are added additively, breaking changes bump the version, and every list is always an array. See the README's Scripting section for the full schema.",
			},
		},
	},
	"0.23.0": {
		headline: "Polish & reliability — kinder errors, honest notices, saved views.",
		items: []whatsNewItem{
			{
				title: "Actionable auth errors",
				desc:  "An expired or revoked token now says so and names the fix for where the token came from: $GITHUB_TOKEN points at the regenerate URL, a gh CLI login points at gh auth refresh. Under-scoped tokens name the missing scopes.",
			},
			{
				title: "Watched entries never vanish silently",
				desc:  "A watch_repos entry that no longer resolves (renamed, deleted, gone private) surfaces as a small notice under the Repos tab naming the stale refs, instead of disappearing without a trace. Transient network blips still pass quietly.",
			},
			{
				title: "Your view, every launch",
				desc:  "Three new config keys — default_sort, default_work_filter and default_star_history — seed the list tabs' sort, the Repos work filter and the star-history mode at startup, so octoscope opens the way you like it.",
			},
		},
	},
	"0.22.0": {
		headline: "Respect NO_COLOR — a calmer, monochrome octoscope.",
		items: []whatsNewItem{
			{
				title: "NO_COLOR / --no-color",
				desc:  "octoscope now honours the NO_COLOR convention: set NO_COLOR in your environment, or pass --no-color, and it switches to the zero-chroma monochrome theme, overriding --theme and the config. It's per-run only — your saved theme and accent stay untouched and come back the moment NO_COLOR is unset.",
			},
		},
	},
	"0.21.0": {
		headline: "Pin the issues you keep coming back to.",
		items: []whatsNewItem{
			{
				title: "Pinned issues",
				desc:  "Press P on an issue row (or pick Pin from the action menu) to pin or unpin it. Pinned issues stick to the top of the Issues tab in the order you pin them, and they compose with the sort cycle (s) and the / search just like pinned repos. The set is saved to pinned_issues in your config, so the next launch brings them right back.",
			},
		},
	},
	"0.20.2": {
		headline: "Hardening & housekeeping — a stronger, fresher build.",
		items: []whatsNewItem{
			{
				title: "Stronger terminal-injection defense",
				desc:  "The sanitizer that scrubs GitHub-sourced text before octoscope paints it now also strips UTF-8-encoded C1 control sequences (the 8-bit CSI/OSC/DCS introducers), not just the 7-bit ESC forms — on both the fetch and markdown paths.",
			},
			{
				title: "Fresher, safer build",
				desc:  "Built on a patched Go toolchain (closing several standard-library security advisories) with refreshed dependencies, and CI now scans dependencies for known vulnerabilities on every change.",
			},
		},
	},
	"0.20.1": {
		headline: "A small polish on the support links.",
		items: []whatsNewItem{
			{
				title: "Buy me a coffee on this tab",
				desc:  "The Support octoscope section here now offers the one-off \"buy me a coffee\" tip (press b) alongside recurring GitHub Sponsors (press o), mirroring the launch splash.",
			},
		},
	},
	"0.20.0": {
		headline: "Integrity — scan your repos for the supply-chain worm.",
		items: []whatsNewItem{
			{
				title: "Supply-chain integrity scan",
				desc:  "Open a repo's action menu (space) and pick Security scan to check it for the Shai-Hulud / Miasma class of attack — an implant pushed to your repos that auto-runs when you open them in an AI editor or install them. It scores by what matters (auto-execution surface, oversized/obfuscated payloads, forged or unsigned commit tips), not by a single filename, so renamed variants still trip it. Read-only: it explains the findings and hands you a fix script plus the right revoke links — it never touches the repo.",
			},
			{
				title: "Buy me a coffee",
				desc:  "The launch splash now offers a one-off donation (press b) alongside recurring GitHub Sponsors (press o).",
			},
		},
	},
	"0.19.0": {
		headline: "Freshness & correctness — stay current, count everything.",
		items: []whatsNewItem{
			{
				title: "Update notice",
				desc:  "octoscope now checks on launch (and hourly) whether a newer release is out, and shows a quiet line under the banner with the right upgrade command for how you installed it — brew, go install, gh extension or download. It never self-updates. Disable with check_for_updates = false.",
			},
			{
				title: "Accurate totals past 100 repos",
				desc:  "The dashboard used to count only your first 100 repositories, under-counting stars, forks, open issues/PRs and language bytes on prolific accounts. It now paginates through them all (up to 500), so the aggregates — and the Repos list — are complete.",
			},
		},
	},
	"0.18.0": {
		headline: "Insight — see further without leaving the terminal.",
		items: []whatsNewItem{
			{
				title: "Cumulative star history",
				desc:  "Inside a repo's detail view, press v to switch the 12-month star sparkline between weekly density and a cumulative growth curve (star-history.com style).",
			},
			{
				title: "Rate-limit details on %",
				desc:  "A per-resource breakdown of every REST + GraphQL budget — used, remaining, reset — straight from GitHub's free /rate_limit endpoint. The footer chip tells you how you're doing; the panel tells you why.",
			},
			{
				title: "Work filters in Repos",
				desc:  "Press w to cycle quick presets: PRs open, CI broken, stale 90d. Composes with the / search and spans pinned, owned and watched sections alike. esc clears.",
			},
		},
	},
	"0.17.0": {
		headline: "Hardening & polish — lighter, safer, clickable.",
		items: []whatsNewItem{
			{
				title: "Lighter on the GitHub API",
				desc:  "Auto-refresh now keeps exactly one timer no matter how often you refresh or change the interval — it no longer speeds up (and burns rate-limit budget) the more you use it.",
			},
			{
				title: "Clickable links",
				desc:  "The Sponsors and release-notes URLs are now OSC 8 terminal hyperlinks — click them where your terminal supports it; plain text everywhere else.",
			},
			{
				title: "Sturdier",
				desc:  "Transient GitHub 5xx errors (the occasional 502 on a busy account) are now retried automatically before showing a clean message — no more raw HTML error dump. A zero / negative / tiny refresh_interval is also floored so it can't peg the API.",
			},
			{
				title: "Search niceties",
				desc:  "Pasting into the list filter (/) now works, and backspace is multibyte-safe. Diffs respect monochromatic themes too.",
			},
		},
	},
	"0.16.0": {
		headline: "Support octoscope, and never miss what changed.",
		items: []whatsNewItem{
			{
				title: "Sponsor splash at launch",
				desc:  "A quick prompt to support octoscope's development. Press o to open the Sponsors page, c to copy the link, or any key to dismiss. Suppressed under --public-only; opt out with show_sponsor = false or --no-sponsor.",
			},
			{
				// "6" is correct *for v0.16.0* and deliberately left alone.
				// These entries are frozen release notes, not current
				// documentation: the tab only ever renders the running
				// version's own entry, so nobody on a later build reads
				// this one. Rewriting it to today's keymap would make a
				// historical note wrong about its own release. Reviewed as
				// a stale keymap on #132 — it is not one, and the actually
				// stale copies were on the landing and in the guide index.
				title: "This “What's new” tab",
				desc:  "See the highlights of the version you're running without leaving the terminal — jump here any time with 6.",
			},
			{
				title: "Keyboard-shortcut overlay",
				desc:  "Press ? on any tab for a full keymap, grouped by area — no need to leave the app to remember a binding.",
			},
		},
	},
}

// whatsNewInSeason is what the tab shows, in place of whatsNew's entry,
// while a seasonal theme that release shipped is in season. A seasonal
// theme is there to be found on the screen on its first day, not read
// about before it: until then the tab says only what else the release
// did, and from that day it also says what happened to the colours.
var whatsNewInSeason = map[string]map[string]whatsNewEntry{
	"0.41.3": {"christmas": whatsNew0413Christmas},
	"0.41.2": {"christmas": whatsNew0412Christmas},
	"0.41.1": {"christmas": whatsNew0411Christmas},
	"0.41.0": {"christmas": whatsNew041Christmas},
}

// whatsNewAt returns the entry the tab shows for version on now's date.
func whatsNewAt(version string, now time.Time) (whatsNewEntry, bool) {
	if entry, ok := whatsNewInSeason[version][seasonalTheme(now)]; ok {
		return entry, true
	}
	entry, ok := whatsNew[version]
	return entry, ok
}

// releasesURL is the GitHub Releases index — the full, per-version
// notes that the in-app bundled highlights only summarise.
const releasesURL = "https://github.com/gfazioli/octoscope/releases"

// HasBundledHighlights reports whether the What's new tab has an entry
// bundled for this version. The map itself stays unexported — this is
// the only thing outside the package that needs to know, and it exists
// so package main can assert the running version is covered.
//
// The miss path is deliberately graceful: the tab renders a link to the
// release notes rather than the previous release's highlights. That is
// the right behaviour, and it is exactly what makes a forgotten entry
// invisible — so the assertion has to live somewhere that runs.
func HasBundledHighlights(version string) bool {
	_, ok := whatsNew[version]
	return ok
}

// renderWhatsNewTab draws the What's new tab body: the running version's
// bundled highlights (or a fallback link) followed by a sponsor section.
// `version` is main.version (no leading "v"); `available` is the content
// width for wrapping; now is the date the entry is read on (whatsNewAt).
func renderWhatsNewTab(version string, available int, now time.Time) string {
	wrapW := available
	if wrapW > 72 {
		wrapW = 72
	}
	if wrapW < 20 {
		wrapW = 20
	}

	var b strings.Builder
	b.WriteString(boldStyle.Foreground(colAccent).Render(wrapTo("What's new in v"+version, wrapW)))
	b.WriteString("\n\n")

	if entry, ok := whatsNewAt(version, now); ok {
		if entry.headline != "" {
			b.WriteString(mutedStyle.Render(wrapTo(entry.headline, wrapW)))
			b.WriteString("\n\n")
		}
		for i, it := range entry.items {
			if i > 0 {
				b.WriteString("\n\n")
			}
			// The title wraps to the same budget as the description
			// beneath it. It used to be written straight out, so a title
			// longer than the pane simply overhung — 13 cells past the
			// edge of a 50-column terminal, measured, while the body under
			// it wrapped cleanly. The bullet takes the place of the first
			// line's indent, so a wrapped title's later lines sit under
			// the text rather than under the marker.
			wrappedTitle := indentBlock(valueStyle.Render(wrapTo(it.title, wrapW-2)), "  ")
			b.WriteString(boldStyle.Foreground(colAccent).Render("• ") +
				strings.TrimPrefix(wrappedTitle, "  "))
			if it.desc != "" {
				// Wrap to wrapW-2: indentBlock prepends 2 spaces to every
				// line, so the wrapped body must be 2 cells narrower to
				// keep the indented block inside the content budget.
				b.WriteString("\n" + indentBlock(mutedStyle.Render(wrapTo(it.desc, wrapW-2)), "  "))
			}
		}

		// We surface only the running version's highlights — point at the
		// full, per-version notes on GitHub. Left unwrapped so the URL
		// stays copy-pasteable.
		b.WriteString("\n\n")
		b.WriteString(mutedStyle.Render("Full release notes → ") + hyperlink(releasesURL, valueStyle.Render(releasesURL)))
	} else {
		// Running version has no bundled highlights (dev build, or the
		// table wasn't updated this release). Don't show stale notes —
		// point at the source of truth instead.
		b.WriteString(mutedStyle.Render(wrapTo("Release highlights for this version aren't bundled.", wrapW)))
		b.WriteString("\n")
		// The URL is left unwrapped on purpose so it stays copy-pasteable.
		b.WriteString(mutedStyle.Render("See ") + hyperlink(releasesURL, valueStyle.Render(releasesURL)))
	}

	// Sponsor section — the persistent home for the ask the launch
	// splash makes transiently. Same URL; o/c are wired in the What's
	// new tab's key handler (model.go).
	b.WriteString("\n\n")
	b.WriteString(tabRuleStyle.Render(strings.Repeat("─", wrapW)))
	b.WriteString("\n\n")
	b.WriteString(boldStyle.Foreground(colAccent).Render(wrapTo("♥  Support octoscope", wrapW)))
	b.WriteString("\n")
	b.WriteString(mutedStyle.Render(wrapTo("If octoscope is useful to you, please consider sponsoring:", wrapW)))
	b.WriteString("\n")
	// URLs left unwrapped so they stay copy-pasteable. Recurring
	// GitHub Sponsors first, then the one-off "buy me a coffee" tip —
	// same pairing the launch splash offers. A label that does not fit
	// wraps under itself, three cells in, clear of the key.
	key := func(k, label string) string {
		lines := strings.Split(wrapTo(label, wrapW-3), "\n")
		for i, l := range lines {
			lines[i] = mutedStyle.Render(l)
		}
		return boldStyle.Foreground(colAccent).Render(k) + "  " + strings.Join(lines, "\n   ")
	}
	b.WriteString(key("o", "Sponsor on GitHub  (recurring)"))
	b.WriteString("\n")
	b.WriteString("   " + hyperlink(sponsorURL, valueStyle.Render(sponsorURL)))
	b.WriteString("\n\n")
	b.WriteString(key("b", "Buy me a coffee  (one-off)"))
	b.WriteString("\n")
	b.WriteString("   " + hyperlink(coffeeURL, valueStyle.Render(coffeeURL)))
	b.WriteString("\n\n")
	b.WriteString(keyHintsWithin(wrapW, "o", "sponsor", "b", "coffee", "c", "copy"))

	return b.String()
}

// wrapTo wraps plain text to width cells and trims what lipgloss leaves
// at the end of each line. Its Width wraps at word boundaries but keeps
// the space a line broke on — measured: Width(18) renders
// "Recent activity in " at 19 cells — so every wrapped line in this tab
// could run one cell past its budget (#195). The text is left-aligned
// with no background, so the trimmed padding was never visible.
func wrapTo(s string, width int) string {
	lines := strings.Split(lipgloss.NewStyle().Width(width).Render(s), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n")
}

// indentBlock prefixes every line of s with indent. Used to inset
// wrapped descriptions under their bullet.
func indentBlock(s, indent string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = indent + l
	}
	return strings.Join(lines, "\n")
}
