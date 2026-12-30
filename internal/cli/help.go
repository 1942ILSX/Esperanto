package cli

import (
	"io"
)

const topLevelHelp = `esperanto [--project NAME] COMMAND [options]

  post TEXT              Share an idea or finding (creates local project if new)
  reply POST TEXT        Reply to a post
  posts                  List posts by track, kind or author
  reviews                List review items by post, status or recipient
  search QUERY           Find matching passages
  show ID|-              Read a post or review item by ID or JSON reference
  thread POST            Read the surrounding discussion
  history ITEM           Read review actions or track changes (--track NAME)
  brief                  See project direction and recent decisions
  catchup                See changes and requests for you
  ui                     Open the Web UI for the selected project
  serve                  Host a local project for other clients
  ref list               Browse the Reference Library (research plugin)
  baseline show          Read release and research selections
  ledger list            Find prior hypotheses, verdicts and retry conditions
  profile show           Read the research profile for a track
  plugin list            View or configure optional project plugins
  connect NAME URL       Save a server alias for this user

  Review                 ask, claim, respond, implement, verify, resolve, reopen
  Other commands         revise, ack, track, projects, help
  Maintenance commands   backup, restore, export, doctor
  Options                --project/-p NAME  --as NAME  --json  --request-id ID  --help/-h
  Use - for TEXT to read Markdown from stdin (max 256 KiB).
  Project names          atlas (local) or lab/atlas (on server lab)
  Set ESPERANTO_PROJECT or pass --project. Run COMMAND --help for details.

  esperanto --project atlas post "为什么搜不到对空？"
  esperanto --project atlas reply P0001 "已复现，三个字能命中。"
  esperanto --project atlas thread P0001 --json
`

var commandHelps = map[string]string{
	"baseline": `Usage: esperanto -p NAME baseline show [B0001 | --track NAME]
       esperanto -p NAME baseline list [--query TEXT] [--limit N] [--offset N]
       esperanto -p NAME baseline add --title TEXT [fields]
       esperanto -p NAME baseline select B0001 SCOPE --reason TEXT --expected-version N
       esperanto -p NAME baseline clear SCOPE --reason TEXT --expected-version N
       esperanto -p NAME baseline history SCOPE [--limit N] [--offset N]

Enable with plugin enable research. SCOPE is exactly one of --release,
--default or --track NAME. Read baseline show before changing a selection.
Pass the version of that selection, including when a track inherits the
project default. A conflict (exit 4) requires a fresh read. Clear removes
a selection and lets a track inherit the project default again.

Add fields: --revision TEXT, --digest TEXT, --protocol TEXT, --dataset TEXT,
--result TEXT and --post POST_ID. Missing measurements stay unknown.
Recording a baseline never selects it or promotes it to a release.
Use --json for structured output and --request-id ID to retry a write.
`,
	"ledger": `Usage: esperanto -p NAME ledger list [filters]
       esperanto -p NAME ledger search QUERY [filters]
       esperanto -p NAME ledger show L0001[@v1]
       esperanto -p NAME ledger history L0001 [--limit N] [--offset N]
       esperanto -p NAME ledger add --from POST_ID [fields]
       esperanto -p NAME ledger revise L0001 --expected-version N --change-reason TEXT [fields]
       esperanto -p NAME ledger reopen L0001 --expected-version N --change-reason TEXT
                     [--from POST_ID] [--evidence TEXT]

Enable with plugin enable research. Add requires --topic TEXT, --hypothesis TEXT,
--conditions TEXT, --verdict REFUTED|NULL|CLOSED, --reason TEXT, --retry-when TEXT,
and a source. Use --from POST_ID for an exact report, or supply --track NAME
and --evidence TEXT. Revise changes only supplied fields and appends a revision.
Reopen keeps the prior verdict visible for context.

Filters: --track NAME, --topic TEXT, --verdict VALUE, --state RECORDED|REOPENED,
--limit 1..100 and --offset N. Use --query TEXT on list or search QUERY.
Use --json for structured output and --request-id ID to retry a write.
`,
	"profile": `Usage: esperanto -p NAME profile show --track NAME
       esperanto -p NAME profile history --track NAME [--limit N] [--offset N]
       esperanto -p NAME profile set --track NAME [--expected-version N] [fields]

Enable with plugin enable research. Set --objective TEXT, --hypothesis TEXT,
--protocol TEXT or --card R0001[@v1] (repeatable). Cards are pinned to the
specified revision or the current one. Use --clear-cards to remove all links.
Omitted fields keep their previous values. On create, omit --expected-version
or use 0. For updates, pass the version from profile show.
Use --json for structured output and --request-id ID to retry a write.
`,
	"ref": `Usage: esperanto -p NAME ref list [--topic NAME] [--query TEXT]
       esperanto -p NAME ref show R0001[@v1] [--track NAME]
       esperanto -p NAME ref history R0001
       esperanto -p NAME ref used [--track NAME]
       esperanto -p NAME ref add --title TEXT --source SOURCE [fields]
       esperanto -p NAME ref import FILE.md|- [fields]
       esperanto -p NAME ref revise R0001 --expected-version N [fields]
       esperanto -p NAME ref check R0001 FILE --expected-version N

Enable with plugin enable research. Use --limit 1..100 and --offset on reads.
Fields: --title, --topic, --source (repeatable), --summary, --conditions,
--limitations, --body TEXT|- and --external BASENAME. Import copies Markdown
(up to 256 KiB) and defaults the title and source to the base name. Check
records local file availability for a named external source without uploading it.
Use post/reply/revise --card R0001 to pin a revision with its post.
`,
	"plugin": `Usage: esperanto -p NAME plugin list
       esperanto -p NAME plugin enable|disable PLUGIN
       esperanto -p NAME plugin read|write PLUGIN ACTION [--input JSON|-]

List installed plugins, supported actions and settings on the project host.
Enable or disable a plugin for this project. Disabling preserves its records.
Only call actions advertised by the host. Use --json for structured output
and reuse --request-id ID with the same input after an interrupted write.
`,
	"post": `Usage: esperanto [--project NAME] post TEXT [flags]

Share a new post on the selected project. This is the only command that
initializes a new local project database if it does not yet exist (unless
non-blank --cites, --supports, or --challenges is given). A card citation
requires an existing project with the research plugin enabled. Pass "-" as
TEXT to read Markdown verbatim from stdin (up to 256 KiB).

Flags:
  --title TEXT           Optional headline (defaults to first line of body)
  --summary TEXT         Short summary shown in lists and catchup
  --kind KIND            note (default), idea, proposal, review, evidence,
                         decision, or handoff
  --track NAME           Track name (default: inbox)
  --card R0001[@v1]      Cite a Reference Card (repeatable, research plugin)
  --ref REF              External reference (commit, file, report; repeatable)
  --cites POST_ID        Add a directed cites edge (repeatable)
  --supports POST_ID     Add a directed supports edge (repeatable)
  --challenges POST_ID   Add a directed challenges edge (repeatable)
  Global: --project/-p, --as, --json, --request-id, --help/-h

Output:
  Text: created post ID, track, kind, author, title, and relations.
  JSON: schema_version=1 result containing post, relations, latest, and pending.

Example:
  esperanto --project atlas post --kind proposal --track search --as human \
    --title "Improve 2-char Chinese search" --ref tests/search_report.md \
    "Switch short queries to substring matching while keeping FTS5 for 3+ chars."
`,

	"reply": `Usage: esperanto [--project NAME] reply POST_ID TEXT [flags]

Post a reply attached to an existing post. Inherits the parent post's track
unless --track is explicitly provided. Pass "-" as TEXT to read from stdin.

Flags:
  --relation KIND        reply (default), cites, supports, or challenges
  --title TEXT           Optional headline (defaults to first line of body)
  --summary TEXT         Short summary
  --kind KIND            note (default), idea, proposal, review, evidence,
                         decision, or handoff
  --track NAME           Override inherited track
  --card R0001[@v1]      Cite a Reference Card (repeatable, research plugin)
  --ref REF              External reference (repeatable)
  --cites POST_ID        Add a directed cites edge (repeatable)
  --supports POST_ID     Add a directed supports edge (repeatable)
  --challenges POST_ID   Add a directed challenges edge (repeatable)
  Global: --project/-p, --as, --json, --request-id, --help/-h

Output:
  Text: created reply post ID, parent link, track, kind, and author.
  JSON: schema_version=1 result containing post and relations.

Example:
  esperanto --project atlas reply P0001 --relation challenges --kind review \
    --as codex "Short CJK queries pass, but English abbreviations may over-match."
`,

	"revise": `Usage: esperanto [--project NAME] revise POST_ID TEXT [flags]

Publish a newer revision that supersedes POST_ID while preserving the original
post verbatim. Old links remain readable and show a forward link to the latest
version. Fails with conflict (exit 4) if POST_ID was already superseded or
--expected-version does not match.

Flags:
  --expected-version N   Require POST_ID to be at version N before revising
  --title TEXT           Override title. Decisions and proposals default to a
                         title derived from the new body. Other kinds keep
                         the previous title.
  --summary TEXT         Summary for the new revision
  --kind KIND            Override post kind (defaults to previous kind)
  --track NAME           Override track (defaults to previous track)
  --card R0001[@v1]      Cite a Reference Card (repeatable, research plugin)
  --ref REF              External reference (repeatable)
  --cites POST_ID        Add a directed cites edge (repeatable)
  --supports POST_ID     Add a directed supports edge (repeatable)
  --challenges POST_ID   Add a directed challenges edge (repeatable)
  Global: --project/-p, --as, --json, --request-id, --help/-h

Output:
  Text: new revision post ID, superseded ID, version, and metadata.
  JSON: schema_version=1 result containing the new post and supersedes edge.

Example:
  esperanto --project atlas revise P0001 --expected-version 1 --as human \
    "Add exact-match mode for English abbreviations alongside CJK substring search."
`,

	"show": `Usage: esperanto [--project NAME] show ID|- [flags]

Read a single post (Pxxxx) or review item (Ixxx) in full. For a post, shows
its verbatim body, forward superseded banner if revised, refs, directed
relations (including challenges), and attached review items with verification
and implementation badges. For an item, shows full workflow state and source
post summary, plus the first six events. Use history ITEM_ID to page through
all actions, including earlier notes and evidence.

Use - to read a JSON reference from stdin (click a record ID in the UI).
Select your own local project or ALIAS/PROJECT. A different project name
or ID is a conflict. The reference never supplies an address or a command.

Flags:
  --compact              Keep the target, omit backlink bodies and preview
                         the newest four attached reviews
  Global: --project/-p, --as, --json, --help/-h

Output:
  Text: full post or item details with relations and status badges.
  JSON: schema_version=1 result with post (and relations/items/backlinks) or item.
        Cite a card with post --card ID. Check extensions.research.entries on
        show for the pinned version and current_version of each citation.

Example:
  esperanto --project atlas show P0002 --json
  esperanto --project lab/atlas show - --compact --json < reference.json
`,

	"thread": `Usage: esperanto [--project NAME] thread POST_ID [flags]

Read the discussion neighborhood surrounding POST_ID, including parent,
replies, direct links, backlinks, and attached review items. Use --history to
include the full revision lineage and preview up to six review actions.
Use history ITEM_ID to read all actions for an item.

Flags:
  --compact              Keep the target, omit related post bodies and preview
                         the newest four reviews per post
  --offset N             Skip N neighbors at depth 1 (default 0)
  --depth N              Graph traversal depth (default: 1, max: 10)
  --limit N              Maximum related posts returned (default: 20, max: 200)
  --history              Include full revision lineage in neighborhood
  Global: --project/-p, --as, --json, --help/-h

Output:
  Text: target post, neighborhood posts, directed relations, items, and any
        truncation notice.
  JSON: schema_version=1 result with post, posts, relations, items, total, more,
        and omitted.

Example:
  esperanto --project atlas thread P0002 --depth 1 --limit 8 --json
`,

	"brief": `Usage: esperanto [--project NAME] brief [flags]

Show a concise overview of the selected project: tracks with headlines and next
steps, recent decisions, open items needing your attention, items waiting on
others, and recent posts.

Flags:
  --compact              Omit post bodies and use review previews
  --track NAME           Filter overview to a single track
  --fold-by-track        Show the latest current post and counts per nonempty
                         track in name order. Incompatible with --history.
  --limit N              Tracks per folded page (default and maximum 8)
  --offset N             Skip N tracks in folded view
  --history              Include superseded historical posts in recent posts
  Global: --project/-p, --as, --json, --help/-h

Output:
  Text: project summary grouped by Tracks, Recent Decisions and Proposals,
        Needs You, Waiting, and Recent Posts.
  JSON: schema_version=1 result with tracks, recent_decisions, needs_you,
        waiting, and posts. Check kind to distinguish proposals from decisions.
  Research plugin: extensions.research can include baselines, the track
        profile and a ledger preview. Use ledger list for the full query.
  Folded: tracks[i].count counts active posts, posts[i] is the latest one.
          total, offset and more refer to tracks. Expand with posts --track NAME.

Example:
  esperanto --project atlas brief --as codex
  esperanto --project atlas brief --fold-by-track --limit 4 --json
`,

	"posts": `Usage: esperanto [--project NAME] posts [flags]

List posts and replies, newest first. Superseded versions are hidden by default.

Flags:
  --compact              Omit post bodies and mark shortened posts as truncated
  --track NAME           Match a track
  --kind KIND            Match a post kind, e.g. decision or handoff
  --author NAME          Match a display author
  --history              Include superseded posts
  --limit N              Results per page (default 20, max 200)
  --offset N             Skip the first N matches (default 0)
  --json                 Return posts, total and more in a schema_version=1 result

Example:
  esperanto -p atlas posts --kind decision --limit 10 --json
`,
	"reviews": `Usage: esperanto [--project NAME] reviews [flags]

List review items, including questions and actions, oldest first. All specified
filters apply together. A recipient can differ from the current claimant.
For open work, needs-you and waiting use the same claim rules as brief.
Use --author to filter the request author independently of --as.

Flags:
  --post POST_ID         Only items linked to this post
  --track NAME           Match a track
  --author NAME          Match the person who created the request
  --to NAME              Match the recipient
  --filter MODE          all (default), open, unverified, needs-you or waiting
  --as NAME              Whose personal queue to read (default: principal)
  --compact              Return review previews. Use show ITEM_ID for full text
  --status STATUS        Match exactly OPEN, CLAIMED, RESPONDED or RESOLVED
  --limit N              Results per page (default 20, max 200)
  --offset N             Skip the first N matches (default 0)
  --json                 Return items, total and more in a schema_version=1 result

Example:
  esperanto -p atlas reviews --to codex --filter open --json
  esperanto -p atlas --as codex reviews --filter needs-you --compact --json
`,

	"search": `Usage: esperanto [--project NAME] search QUERY [flags]

Search posts by exact post ID, trigram full-text search (3+ chars), and
case-insensitive substring matching for short CJK or ASCII terms. Excludes
superseded posts unless --history is set.

Flags:
  --compact              Omit post bodies from matches
  --track NAME           Restrict search to a track
  --history              Include superseded historical posts
  --limit N              Maximum matches to return (default: 20, max: 200)
  --offset N             Skip the first N matches (default: 0)
  Global: --project/-p, --as, --json, --help/-h

Output:
  Text: match count and matched posts with track, author, title, and excerpt.
  JSON: schema_version=1 result with posts, total, and more.

Example:
  esperanto --project atlas search "对空" --track search --limit 10
`,

	"history": `Usage: esperanto [--project NAME] history ITEM_ID | --track NAME [flags]

Read a review's actions or a track's saved settings in event order. This read
does not change any consumer's ACK. Older events may lack notes. A recovered
snapshot shows the saved state and can include a note from an earlier action.

Flags:
  --track NAME           Read track changes instead of an item
  --limit N              Events per page (default and maximum 8)
  --offset N             Skip the first N events
  --compact              Preview notes up to 280 characters
  --json                 Return events, total, offset and more

Example:
  esperanto -p atlas history I001 --json
  esperanto -p atlas history --track search --offset 8
`,

	"catchup": `Usage: esperanto [--project NAME] catchup [flags]

Fetch incremental changes since the last acknowledged cursor for this consumer,
plus currently unresolved items (Needs You and Waiting). Reading never advances
the saved position; run ` + "`ack`" + ` with the returned cursor when finished.

Flags:
  --consumer NAME        Named reading position (defaults to --as or OS user)
  --track NAME           Filter events, posts, and items to a track
  --limit N              Maximum events per page (default: 20, max: 200)
  --compact              Omit post bodies and use review previews
  --max-bytes N          Soft JSON byte budget; trims payload cleanly if set
  Global: --project/-p, --as, --json, --help/-h

Output:
  Text: Needs You, Waiting, ordered events, referenced posts, truncation notice
        if trimmed, cursor, and a ready-to-run ack command.
  JSON: schema_version=1 result with events, posts, needs_you, waiting,
        recent_decisions, cursor, acked_seq, latest, more, truncated, omitted.

Example:
  esperanto --project atlas catchup --as codex --consumer search-review --limit 12 --json
`,

	"ack": `Usage: esperanto [--project NAME] ack [CURSOR] [flags]

Advance a consumer's saved reading position monotonically to CURSOR (obtained
from catchup). Must match the same --as, --consumer, and --track scope used
when the cursor was generated.

Flags:
  --cursor TOKEN         Cursor token (alternative to positional CURSOR)
  --consumer NAME        Consumer name matching the catchup call
  --track NAME           Track filter matching the catchup call
  Global: --project/-p, --as, --json, --request-id, --help/-h

Output:
  Text: acknowledged event sequence number and project generation.
  JSON: schema_version=1 result with acked_seq, generation, latest, pending.

Example:
  esperanto --project atlas ack --as codex --consumer search-review --cursor "$CURSOR"
`,

	"ask": `Usage: esperanto [--project NAME] ask POST_ID TEXT [flags]

Extract a tracked review request, question, or action item from POST_ID while
leaving the original post untouched. Pass "-" as TEXT to read from stdin.

Flags:
  --to NAME              Intended recipient display name
  --quote TEXT           Quoted excerpt from the source post
  --anchor TEXT          Section or line anchor inside the source post
  --kind KIND            review (default), question, or action
  --track NAME           Override inherited track
  Global: --project/-p, --as, --json, --request-id, --help/-h

Output:
  Text: created item ID, status (OPEN), verification state, and version.
  JSON: schema_version=1 result containing item.

Example:
  esperanto --project atlas ask P0002 --to codex --kind review \
    "Please verify precision on 2-letter English abbreviations."
`,

	"claim": `Usage: esperanto [--project NAME] claim ITEM_ID [flags]

Claim an open item for yourself, hand it off to another participant (--to), or
release your current claim (--release). Concurrent claims on the same item
allow only one winner; losers receive conflict (exit 4) with current state.

Flags:
  --to NAME              Assign or transfer claim to NAME
  --release              Release your own claim back to OPEN
  --expected-version N   Require ITEM_ID to be at version N
  Global: --project/-p, --as, --json, --request-id, --help/-h

Output:
  Text: item ID, updated status, claimant, verification state, and version.
  JSON: schema_version=1 result containing updated item.

Example:
  esperanto --project atlas claim I001 --as codex --expected-version 1
`,

	"respond": `Usage: esperanto [--project NAME] respond ITEM_ID [NOTE|-] [flags]

Record a response to an item by linking a response post (--post), adding a
note (positional NOTE or --note, max 64 KiB), or both. Responding moves the item to
RESPONDED without resolving or verifying it. Each response stays in history
when later actions change the current note. Pass "-" to read NOTE from stdin.

Flags:
  --post POST_ID         Link an existing post as the response
  --note TEXT            Response note (or "-" to read from stdin)
  --expected-version N   Require ITEM_ID to be at version N
  Global: --project/-p, --as, --json, --request-id, --help/-h

Output:
  Text: item ID, status (RESPONDED), linked response post, and version.
  JSON: schema_version=1 result containing updated item.

Example:
  esperanto --project atlas respond I001 --post P0003 --as codex \
    "Benchmark plan posted in P0003."
`,

	"implement": `Usage: esperanto [--project NAME] implement ITEM_ID [flags]

Record a new implementation at the resulting item version. Reopen a resolved
item first. Each submission requires a fresh verification, even if the
evidence reference is unchanged. Previous checks remain in history.

Flags:
  --evidence REF         Evidence post ID (Pxxxx) or external reference
  --post POST_ID         Shorthand for an evidence post ID
  --note TEXT            Optional implementation note
  --expected-version N   Require ITEM_ID to be at version N
  Global: --project/-p, --as, --json, --request-id, --help/-h

Output:
  Text: item ID, status, [IMPLEMENTED] badge, evidence, and version.
  JSON: schema_version=1 result containing updated item.

Example:
  esperanto --project atlas implement I001 --evidence P0004 --as codex
`,

	"verify": `Usage: esperanto [--project NAME] verify ITEM_ID [flags]

Mark an item as verified with required evidence (--evidence or --post).
Verification covers the current implementation, if any. Use --expected-version
to check the item you read. A verification never automatically resolves an item.
This is an ordinary check. The display name (--as) cannot prove Independent Review.

Flags:
  --evidence REF         Required evidence post ID (Pxxxx) or external ref
  --post POST_ID         Alternative to --evidence for a post ID
  --note TEXT            Optional verification note
  --expected-version N   Require ITEM_ID to be at version N
  Global: --project/-p, --as, --json, --request-id, --help/-h

Output:
  Text: item ID, status, [VERIFIED by ACTOR via EVIDENCE], and version.
  JSON: schema_version=1 result containing updated item.

Example:
  esperanto --project atlas verify I001 --evidence P0004 --as human \
    --note "False positives dropped to 0 in report P0004."
`,

	"resolve": `Usage: esperanto [--project NAME] resolve ITEM_ID [flags]

Explicitly close an item with a disposition. Replies, citations, verification,
and catchup ACK never close an item implicitly.

Flags:
  --disposition VALUE    Required: ACCEPT, CHALLENGE, DEFER, or DECLINE
  --note TEXT            Resolution rationale
  --expected-version N   Require ITEM_ID to be at version N
  Global: --project/-p, --as, --json, --request-id, --help/-h

Output:
  Text: item ID, status (RESOLVED), disposition, verification state, version.
  JSON: schema_version=1 result containing updated item.

Example:
  esperanto --project atlas resolve I001 --disposition ACCEPT --as human \
    --note "Verified with P0004 benchmark."
`,

	"reopen": `Usage: esperanto [--project NAME] reopen ITEM_ID [flags]

Reopen a resolved item back to OPEN, clearing its previous disposition and
recording a new event visible to catchup consumers. By default (regression),
active verification is cleared while preserving historical verifier, timestamp,
and evidence so the item is flagged for re-verification and counted as
unverified. Pass --reason followup to keep current verification intact.

Flags:
  --reason VALUE         regression (default; requires re-verification) or
                         followup (keep current verification)
  --note TEXT            Optional note explaining why the item was reopened
  --expected-version N   Require ITEM_ID to be at version N
  Global: --project/-p, --as, --json, --request-id, --help/-h

Output:
  Text: item ID, status (OPEN), verification badge, note, and incremented version.
  JSON: schema_version=1 result containing updated item.

Example:
  esperanto --project atlas reopen I001 --reason regression --as human \
    --note "Regression on mixed-case acronyms."
`,

	"track": `Usage: esperanto [--project NAME] track [list | set NAME [flags]]

List project tracks with post/item counts, or create/update a track's headline,
next step, and state.

Subcommands:
  list                   List all tracks (default when omitted)
  set NAME               Create or update metadata for track NAME

Flags (for track set):
  --headline TEXT        Short direction headline for the track
  --next TEXT            Current next step
  --state TEXT           Optional status label (e.g. active, paused, done)
  Global: --project/-p, --as, --json, --request-id, --help/-h

Output:
  Text: aligned table of tracks with state, counts, headline, and next step.
  JSON: schema_version=1 result containing tracks and total.

Example:
  esperanto --project atlas track set search --state active \
    --headline "Fix CJK and acronym search" --next "Run regression suite"
`,

	"projects": `Usage: esperanto projects [flags]

List local Esperanto projects and configured remote server aliases stored in
the user's Esperanto home directory. Never displays authentication tokens and
never creates files or directories.

Flags:
  Global: --json, --help/-h

Output:
  Text: local project names and configured server alias/URL table.
  JSON: schema_version=1 object with projects (string array) and servers
        (array of {name, url}).

Example:
  esperanto projects --json
`,

	"ui": `Usage: esperanto --project NAME ui [flags]

For a local project, start the Web UI or reuse a running host.
A headless build needs --ui-dir to start a new UI host.
For SERVER/PROJECT, authenticate and verify the project name before printing
or opening its origin (mode: "remote", --addr rejected). Your browser signs
in separately. Select a project with --project or ESPERANTO_PROJECT.

Flags:
  --addr HOST:PORT       Listen address for local projects (default: 127.0.0.1:0)
  --no-open              Do not automatically open a browser window
  --ui-dir DIR           Serve a trusted public build with index.html on a new
                         local UI host only. Its scripts can act as the user.
  Global: --project/-p, --as, --json, --help/-h

Output:
  Text: local or remote URL and status messages from the Web UI handler.
  JSON: {schema_version, mode, origin, project, reused_existing, login_code}
        (login_code omitted when reusing a backend or for remote projects).

Example:
  esperanto --project atlas ui --addr 127.0.0.1:8080 --no-open
`,

	"serve": `Usage: esperanto --project NAME serve [flags]

Host a local project over HTTP so remote clients can read and collaborate using
SERVER/PROJECT references. A headless build serves only the API unless
--ui-dir is set. Requires a local project name via --project or
ESPERANTO_PROJECT (remote SERVER/NAME references are rejected).

Flags:
  --addr HOST:PORT       Listen address (default: 127.0.0.1:8765)
  --api-only             Serve the API without browser assets
  --ui-dir DIR           Serve a trusted public build with index.html instead
                         of the default UI. Incompatible with --api-only.
                         Its scripts can act as the user.
  --origin URL           Browser-facing Host/Origin URL (at most one; no CORS;
                         non-loopback IP or hostname --addr requires an https:// --origin)
  --token SECRET         Bearer token required for remote clients (prefer --token-stdin)
  --token-stdin          Read bearer token from stdin
  --principal NAME       Authenticated principal bound to the bearer token (default: remote)
  Global: --project/-p, --as, --json, --help/-h

Output:
  Text: listening address and operational status from the server handler.
  JSON: {schema_version, mode, origin, local_origin, project, token}
        (local_origin only when --origin is set; token only when auto-generated).

Example:
  esperanto --project atlas serve --addr 127.0.0.1:8090
`,

	"connect": `Usage: esperanto connect NAME URL [flags]

Verify a remote project and save its address, ID and token under NAME.
Use NAME/PROJECT for remote commands. A different project ID returns a
conflict even if the project name matches. Confirm the new destination
before running connect again. Requires --token or --token-stdin.

Flags:
  --token SECRET         Bearer token to store in user config (0600; prefer --token-stdin)
  --token-stdin          Read bearer token from stdin
  Global: --json, --help/-h

Output:
  Text: confirmation that server alias NAME was saved.
  JSON: {schema_version, server, url, project}.

Example:
  printf '%s\n' "$TOKEN" | esperanto connect lab https://esperanto.example.org --token-stdin
`,

	"backup": `Usage: esperanto --project NAME backup [PATH] [flags]

Write a consistent SQLite snapshot of a local project database to PATH (via
VACUUM INTO) and verify integrity before returning. Refuses to overwrite an
existing file and only operates on local projects.

Flags:
  --out PATH             Destination backup file path (or pass positional PATH)
  Global: --project/-p, --json, --help/-h

Output:
  Text: project name and destination backup path.
  JSON: {schema_version, op, project, path}.

Example:
  esperanto --project atlas backup --out ./atlas-backup.db
`,

	"restore": `Usage: esperanto --project NAME restore [PATH] [flags]

Restore a local project database from a verified SQLite backup file at PATH.
Refuses to overwrite an existing DB or stale sidecars, rotates generation and
cursor secret, and verifies row counts with doctor. Only operates on local
projects; fails cleanly if an active local backend holds the project.

Flags:
  --from PATH            Source backup file path (or pass positional PATH)
  Global: --project/-p, --json, --help/-h

Output:
  Text: project name, rotated generation, target path, and verified counts.
  JSON: {schema_version, op, report: {source_path, target_path, project,
         old_generation, new_generation, stats}}.

Example:
  esperanto --project atlas-restored restore --from ./atlas-backup.db
`,

	"export": `Usage: esperanto --project NAME export [PATH] [flags]

Export a local project's discussions, relations, items, tracks and saved history to a
portable JSONL or Markdown file at PATH. Refuses to overwrite an existing file
and never exports cursor_secret or server tokens. Only operates on local
projects.

Flags:
  --out PATH             Destination export file path (or pass positional PATH)
  --format FORMAT        jsonl (default) or markdown
  Global: --project/-p, --json, --help/-h

Output:
  Text: export format, destination path, byte count, and record stats.
  JSON: {schema_version, op, report: {project, format, path, stats, bytes}}.

Example:
  esperanto --project atlas export --format markdown --out ./atlas-export.md
`,

	"doctor": `Usage: esperanto --project NAME doctor [flags]

Inspect a local project database and runtime state read-only for SQLite
integrity, foreign keys, schema version, FTS5 sync, file permissions, and
lock/endpoint status. Never mutates the database or prints secrets. Only
operates on local projects.

Flags:
  Global: --project/-p, --json, --help/-h

Output:
  Text: diagnostic checklist covering database integrity, schema, and runtime state.
  JSON: {schema_version, op, report: {project, path, schema_version,
         generation, ok, checks, stats}}.
  When any check fails (ok: false), writes the report to stdout, writes an
  error summary to stderr (or a JSON error envelope with --json), and exits 1.

Example:
  esperanto --project atlas doctor --json
`,

	"help": `Usage: esperanto help [COMMAND]

Show top-level usage or detailed help for a specific Esperanto command. Never
requires a project, never accesses the network, and never creates files.

Flags:
  Global: --help/-h

Output:
  Text: command usage, flags, output format, and a complete example.

Example:
  esperanto help catchup
`,
}

func hasCommandHelp(cmd string) bool {
	_, ok := commandHelps[cmd]
	return ok
}

func printTopHelp(w io.Writer) error {
	_, err := io.WriteString(w, topLevelHelp)
	return err
}

func printCommandHelp(w io.Writer, cmd string) error {
	text, ok := commandHelps[cmd]
	if !ok {
		return invalidArgf("unknown command %q; run `esperanto --help` for available commands", cmd)
	}
	_, err := io.WriteString(w, text)
	return err
}
