# Configuration Reference

Praetor stores its configuration at `~/.config/praetor/config.yaml`. A default config is created on first launch. Most settings can also be changed via the pause menu (Esc).

## Server

```yaml
server:
  host: game.eternalcitygame.com
  port: 8080
  protocol: ws                    # ws or wss
  login_url: https://login.eternalcitygame.com/login.php
  fallback_tcp_port: 6730         # tried only if the WebSocket connection fails
```

## Credentials

```yaml
credentials:
  backend: keyring                  # keyring, encrypted_file, or disabled
  encrypted_file:
    path: ""                        # empty = state/credentials/credentials.enc
    key_env: PRAETOR_CREDENTIALS_KEY
```

`keyring` is the desktop default. On Linux it requires an available Secret
Service provider on the user-session D-Bus, such as GNOME Keyring or KWallet,
with an unlocked default collection. If the keyring is unavailable, Praetor
shows that condition separately from an empty account list. A login without
**Remember this account** remains available, and a save failure after TEC has
accepted a login does not disconnect or block the game session.

`encrypted_file` is intended for headless web services that cannot safely join
a desktop D-Bus session. `key_env` must contain a base64-encoded 32-byte random
key when Praetor starts. For example:

```sh
openssl rand -base64 32
```

The key is removed from Praetor's environment after the store is initialized;
it is never written to `config.yaml` or beside the encrypted file. The store
uses a versioned AES-256-GCM envelope with a fresh nonce on every write,
authenticated decryption, atomic file replacement, and mode `0600`. The
default parent directory is created with mode `0700`. A missing, malformed, or
incorrect key fails startup rather than falling back to another backend.

`disabled` removes account persistence while retaining ordinary interactive
login. Praetor never silently falls back to plaintext credential storage.
Changing credential backends does not migrate accounts automatically. Add the
accounts again under the new backend after confirming the prior store is
backed up or no longer needed.

## Reconnection

```yaml
reconnect:
  enabled: true                   # Auto-reconnect on disconnect
  initial_delay: 1s
  max_delay: 60s
  backoff_multiplier: 2           # Exponential backoff between attempts
```

Toggleable via Esc → Auto Reconnect.

## Scripts

```yaml
scripts:
  - ~/.config/praetor/scripts
  - ~/my-custom-scripts
  - $HOME/git/community-scripts

# Maintained by Script Manager when a local folder is disabled.
disabled_scripts:
  - ~/my-custom-scripts

managed_scripts:
  - id: 3d4bb90a-b9fb-4d82-8e1b-0f51bdd58e1a
    name: praetor-scripts
    url: https://github.com/cyber-godzilla/praetor-scripts.git
    enabled: false
    trust: restricted
    check_on_startup: true
    tracking: tag
    ref: v0.2.4
    installed_commit: 0123456789abcdef
    installed_version: v0.2.4
```

List of trusted local directories to load Lua scripts from. Local directories
share the legacy Lua state and `package.path`, and are scanned for mode files.
Each directory can be enabled or disabled independently in Script Manager. A
disabled directory remains in `scripts` and is recorded in `disabled_scripts`,
so its order is preserved and it can be re-enabled without adding it again.

Supports `~` and `$ENV_VAR` expansion. If empty, defaults to `~/.config/praetor/scripts/`.

Manage local directories and anonymously readable HTTPS Git repositories via
Esc → **Script Manager**. `praetor-scripts` is offered as the suggested
managed source. Managed repositories follow the highest stable semantic-version
tag, falling back to the remote default branch when no stable tag exists.
Startup checks are notification-only. Clicking **Check for updates** applies an
available update in one transaction: Praetor verifies that no Lua mode is
active, temporarily unloads the source, installs and reloads the new checkout,
then restores the source's previous enabled state. A failed update rolls back
the checkout and runtime.

Managed sources install disabled and Restricted. Enabling one adds its managed
checkout to the runtime in an isolated Lua state. Restricted sources can use
Praetor's automation APIs plus the base, table, string, math, and coroutine
libraries, and can `require()` Lua modules only from their own checkout. They
cannot access `os`, `io`, `debug`, `package`, dynamic loaders, or modules from
another source. Marking a source Trusted restores the full legacy Lua standard
library and is an explicit security decision. Local directories retain their
existing Trusted behavior. Praetor owns and may replace or remove only the
checkout under its managed-scripts storage for a managed source; it never
modifies configured local directories.

## Commands

In the GUI and web client, open **Input & commands → Input behavior** to set
**Time between script actions** (`default_delay`) and **Minimum time between script
commands** (`min_interval`) in milliseconds. Saving applies them immediately.
The default delay affects newly queued commands; commands already queued retain
their delay. The minimum also applies to `/play` scripts.

```yaml
commands:
  default_delay: 1s               # Delay between queued commands
  min_interval: 500ms             # Minimum time between any two sends
  max_queue_size: 20              # Maximum commands in queue
  semicolon_delay_ms: 900         # Delay between ;; commands (100-10000)
  unbusy_delay_ms: 100            # Delay after && unbusy response (0-10000)
  high_priority: []               # Commands that jump to front of queue
character_profiles:
  default_id: b7782d7d-5e5d-54d7-8c66-3e3c9a3b1f50
  auto_switch: true               # Follow successful play/sleep commands
  profiles:
    - id: b7782d7d-5e5d-54d7-8c66-3e3c9a3b1f50
      name: Default
      variables_mode: independent
      variables:                  # Typed-input substitutions
        target: scarred bandit
      custom_views: []
      action_sets: []
    - id: 2a764b7a-4145-44d9-9574-3bc2f0fe29cd
      name: Marcus
      account: PlayerOne
      character_number: 1
      variables_mode: independent
      variables:                  # Copied from Default when this profile was created
        target: scarred bandit
      custom_views: []
      action_sets_mode: inherit    # inherit | customize
      action_sets: []
      quick_cycle_mode: inherit
      priority_commands_mode: inherit
```

High priority commands can be configured via Esc → Automation → High-Priority
Commands. When a high-priority command is queued, it's inserted at the front
(after other high-priority items) instead of the back.

### Character profiles

Character-scoped settings are grouped under UUID-addressed profiles. The global
`Default` profile is the fallback and creation template. Variables, Custom Views, Action
Sets, the selected Action Set, Quick Cycle, high-priority commands, display
placement, and Lua persistent data follow the active profile. Existing
`commands.variables`, `ui.custom_tabs`, `ui.action_sets`, and
`ui.selected_action_set_id` values migrate into Default on first load and are
then saved only in the canonical `character_profiles` section.

Manage profiles with **Esc → Character Profiles**. A character profile has the
account used to log in and the character number shown by the game's character
picker. Character numbers must be positive and unique within an account; the
same number may be used by another account. `play 1` selects account character
1 immediately after the command is successfully sent. The two-command form,
`play` followed by `1`, does the same; another intervening command cancels the
pending selection. Matching is case-insensitive for `play` and account names.
An exact `sleep` command returns to Default after it is successfully sent.
Detection observes each expanded game command at successful dispatch, so these
transitions also work inside `;;` / `&&` PraetorScript chains and commands sent
through Lua's `praetor_script()`. Because the game command cannot be recalled,
an automatic character transition stops an active Lua mode before applying the
new profile.
Automatic handling of both `play` and `sleep` can be disabled in the profile
manager or with `character_profiles.auto_switch: false`.

Use the character chip at the right of the automation bar to switch manually.
`/character` opens the same picker; `/character "Marcus Aurelius"` selects by
case-insensitive name, and `/character global` returns to Default. Profile
names are unique case-insensitively, and `Default` and `Global` are reserved.
An active `/play` blocks switching. Slash-command switches also refuse while a
Lua mode is active; the visual picker can offer to stop that mode first.

The GUI's **All** tab keeps its scrollback when you switch characters or log
back into the game in the same window, even with a different game account.
The usual `ui.scrollback` limit applies. Custom views still follow their own
profiles. Closing the window or signing out of the web client clears local history.

Default cannot be deleted and does not have an account or character number.
New profiles receive a snapshot copy of Default's variable list. After creation,
each profile owns its complete list independently: adding, editing, or deleting
a variable affects only that profile, and later Default edits do not propagate.
New profiles live-inherit Action Sets, Quick Cycle, and high-priority commands.
They can switch any collection to Customize, where an empty list is meaningful.
Action Sets can be shared by stable ID (edits
propagate), or copied to a new ID (independent); removing a shared set removes
only that profile's reference unless **Delete everywhere** is confirmed.
Inherited custom components receive new UUIDs so component identity does not
collide between profiles. Each character also receives its own display profile
and Lua persistence namespace. The active character remains session-only and
starts at Default after login or restart.

### PraetorScript

Variables can also be managed via Esc → **Variables** or in the sidebar's
**Variables** tab. Reference one as `${name}` in a typed command, such as
`attack ${target}`. Add a literal fallback after a colon, such as
`${count:25}`: a non-empty saved `count` wins, while a missing or empty one
inserts `25`. References are case-sensitive, and saved values and fallbacks are
substituted once rather than recursively. An unknown reference without a
fallback, or any malformed reference, rejects the entire input line without
sending any part of it. Use `\${` to send a literal `${`.

Use `/set-variable <name> <value>` (or `/set-var`) to create or replace a
saved variable without opening the editor. Names follow the same rules as the
editor: they begin with a letter or underscore and contain only letters,
numbers, and underscores. The remainder of the command becomes the value, so
spaces are supported; use `""` to save an empty value. The change is persisted
and is available immediately to subsequent input and every variable-capable
match or notification field.

Lua modes use `variables.get(name)` and `variables.set(name, value)` to share
the same character-scoped values. Script preferences and resumable workflow
inputs belong here; private reaction steps stay in transient `state`, while
`state.persist` is reserved for accumulated long-term records such as maps and
statistics.

### Variables and wildcard patterns

Highlights, Speech Color character patterns, Custom Tab rules, notification
match patterns, and OOC/Think ignore-list entries all accept `${name}` and
`${name:fallback}`. Notification titles and messages accept the same references.
Expansion uses the current saved value at match or delivery time, is one pass,
and never treats inserted text as commands or markup. Use `\${` for a literal
`${`. An unresolved variable or an empty expanded match pattern matches nothing;
an unresolved notification title or message suppresses that notification and
shows a rate-limited in-app warning. A successfully resolved empty title uses
`Alert`, and an empty message uses the matched game line.

Those match fields share one case-insensitive wildcard language: `*` matches
zero or more characters and `?` matches exactly one Unicode character. Use
`\*`, `\?`, and `\\` for literal `*`, `?`, and `\`. All other regular-expression
punctuation—including `^` and `$`—is literal. Highlights, Custom Views, and
notifications search within one line; Speech Colors and ignore lists match a
complete recognized name. Wildcards never cross a line boundary. Editors show
the current resolved value and flag unresolved or empty patterns before saving.

The two ignore lists use that whole-name form:

```yaml
ignorelist:
  ooc: ["Spam*", "${muted_account}"]
  think: ["Trav?"]
```

OOC entries match recognized account names; Think entries match recognized
character names. They remain independent.

Separate multiple typed commands with `;;` for fixed pacing or `&&` to wait for
roundtime to end. For example, `stand&&climb wall;;look` sends `stand`, waits
for an unbusy response plus the configured 100 ms default before sending
`climb wall`, then waits the configured `;;` delay (900 ms by default) before
sending `look`. Change either delay under Esc → Behavior → Settings.
Each unbusy response advances one pending chain in submission order.
Recognized responses mirror `praetor-scripts`: no longer busy, no longer
stunned, wield/grab/already-wielding confirmations, successful training, and
stopping walking.

A single `;` or `&` remains ordinary text. `\;;` and `\&&` send literal
separators. Praetor splits the line before substituting variables, so a
variable value containing either separator cannot create extra commands. These
features apply to single-line command-input submissions and Action-set buttons.

Use `$()` control steps as complete steps within those chains:

```text
$(wait 2.5)                                      # pause for seconds
$(wait-for "The latch clicks")                   # wait for a future matching line
$(wait-for "The gate opens" timeout 30)          # cancel the chain after 30 seconds
$(wait-for "open" cancel-on "locked" timeout 30)
$(wait-for my.health >= 75 timeout 30)            # wait for a live character value
$(wait-for "safe" cancel-on my.health <= 25)      # values can cancel text waits
$(notify "Training complete")                    # notify, then continue
$(notify "Training" "Complete")                  # custom title and message
$(notify "Vitals" "Health: ${my.health}")        # interpolate at this step
$(set-var target "scarred bandit")               # save target = scarred bandit
$(set-var recorded_health ${my.health})           # copy a live value
$(add-var attempts 1)                             # save attempts = attempts + 1
$(repeat "climb wall" until "You reach the top")
$(repeat "rest" until my.fatigue <= 20)
$(repeat "climb wall" until "You reach the top" cancel-on "You fall")
$(repeat "climb wall" until "You reach the top" max 10)
$(repeat "search" count 5)
$(repeat "search" count ${tries:5} cancel-on "You find nothing")
```

`set-var` creates or replaces the same persisted variables used by `${name}`
references, the Variables editor, `/set-variable`, and Speech Color character
patterns. Its value may be quoted when it contains spaces, and `""` stores an
empty value. `add-var` requires an existing variable whose value is a finite
number, plus a finite numeric amount; it accepts positive, negative, integer,
or decimal amounts. It persists the sum using ordinary decimal notation. Both
steps take effect at their position in a chain, so
`$(set-var attempts 0);;$(add-var attempts 1)` leaves `attempts` set to `1`.

Each directive occupies one chain step, so compose it with the existing
separators—for example, `look;;$(wait 2);;inventory`. Separators around a
directive retain their normal configured delay or unbusy behavior; an explicit
`wait` adds its duration at that point in the chain. The safety exception is a
`wait-for` immediately after a sent command: Praetor arms that matcher before
sending the command so a fast response cannot be missed; the separator there
serves as syntax rather than delaying matcher registration.

`wait-for` can optionally use `cancel-on "text"`, `timeout seconds`, or both.
The cancellation text and timeout stop the entire chain instead of advancing
it. A timeout must be positive. Without either clause, the wait remains active
until it matches or the user presses Stop.

PraetorScript exposes the latest game-reported character values through the
read-only `my.health`, `my.fatigue`, `my.encumbrance`, and `my.satiation`
names. `wait-for`, repeat `until`, and `cancel-on` accept an unquoted live
condition using `==`, `!=`, `<`, `<=`, `>`, or `>=`. Text matchers remain
quoted, so either side of a wait or repeat may independently use text or a live
condition. A value that the game has not reported yet makes a condition false.
`wait-for` checks the latest value immediately and after every relevant game
status update. Repeat retains do-until behavior: it sends the command once, then tests
the live success or cancellation condition.

Use `${my.health}` and the corresponding names anywhere `${name}` expansion is
accepted within a PraetorScript input. Unlike saved variables, `my.*`
references resolve when their individual step executes, so a command or
notification after a wait sees the latest value. `${my.health:unknown}` supplies
a fallback before the first report. The namespace is read-only:
`$(set-var my.health 50)` is invalid, while
`$(set-var recorded_health ${my.health})` copies the current value into an
ordinary saved variable. This live namespace is deliberately not enabled in
highlight, Speech Color, Custom View, ignore-list, or configured notification
patterns.

`repeat` requires a game command (not a local `/` command), sends it
immediately, then reacts after each recognized unbusy response and the
configured unbusy delay. The `until "text"` form sends the command again until
its case-sensitive success substring appears; `until my.field OP number` uses
the live condition instead. Success advances the surrounding chain. `max N`
counts the initial send as attempt 1 and cancels the chain rather than sending
attempt N+1. Without `max`, retries remain unbounded.

The `count N` form sends the command exactly N times. The initial send is count
1, and each remaining send follows an unbusy response and the configured
unbusy delay. After the final send, one final unbusy response and delay advances
the surrounding chain. Count may use a variable or fallback, such as
`count ${tries:5}`. It is intentionally distinct from `until ... max N`: reaching
an exact count completes normally, while reaching `max` without success cancels
the chain as an error. Either repeat form may use `cancel-on "text"`, which
stops the whole chain without advancing; `cancel-on` also accepts a live
condition. Matching is case-sensitive substring matching. Text
arguments may contain separators because quoted strings are parsed before the
outer chain. Escape a quote or backslash inside them as `\"` or `\\`. Use
`\$(` to send a literal `$(`. Variables work in directive arguments and, like
the rest of the line, are validated before anything is sent.

Variables are read afresh every time either is invoked, so edits take effect
immediately. Saved variables also apply to multiline input and `/send` files,
but those paths do not interpret command-chain separators or late-bound
`my.*` values. Other sidebar buttons,
numpad movement, Lua scripts, and `/play` playback bypass typed-input
processing. A single line is limited to 100 commands across both separator
types and control steps. Pending chains are discarded on disconnect. In the
GUI, a dedicated row below the input keeps PraetorScript status on the left and
the Play/Stop and mode controls on the right. The status slot remains visible
as an idle placeholder when no chain is running; an active chain fills it with
the active step, wait/retry state, remaining timeout, and count of additional
concurrent chains, and replaces Play with Stop. A `;;` pacing step shows
its original configured delay for the whole pause rather than counting down;
explicit waits and timed `wait-for` steps count down in whole seconds, rounded
up so a new 30-second wait begins at `30s`. Stop cancels queued
commands, explicit waits, substring reactions, and repeats.

## UI

```yaml
ui:
  display_mode: sidebar           # TUI only: sidebar | topbar | off
  default_tab: all                # Initial tab: all, metrics
  scrollback: 5000                # Lines of scrollback per tab
  sidebar_width: 40               # TUI sidebar width in columns
  gui_sidebar_width: 260          # Legacy GUI width, migrated to Sidebar 1
  minimap_scale: 1.0              # Minimap zoom multiplier (0.5-3.0)
  minimap_height: 12              # TUI minimap height in terminal rows
  gui_minimap_height: 160         # Legacy GUI map height, migrated once
  quick_cycle_modes:              # Modes cycled by Alt+M
    - disable
  color_words: false              # Color word highlighting
  echo_typed_commands: true       # Echo commands you type
  echo_script_commands: true      # Echo commands sent by Lua scripts
  hide_ips: false                 # Scramble IP addresses in text
  input_spellcheck: true          # GUI: spellcheck the command input (webview native)
  mobile_output_font_size: 14     # Web: output size for mobile-width layouts
  mobile_show_toolbar: true       # Web: show Actions / Modes / Menu on mobile
  mobile_show_tab_bar: true       # Web: show the tab selector on mobile
  mobile_hide_navigation_on_input: false # Web: hide map/compass while typing
  mobile_lowercase_first_letter: false   # Web: counter keyboard capitalization
  keep_input_on_send: false       # GUI: retain and select the last sent command
display_profiles:
  default_id: 0b40c7dd-fba7-44cb-83f7-f125f5bc98b3
  profiles:
    - id: 0b40c7dd-fba7-44cb-83f7-f125f5bc98b3
      name: Default
      sidebars_visible: true      # Global Alt+S state
      main:                       # Ordered component placements
        - {component_id: a1ebe82e-7f0d-4ba9-9e00-181d045e3e12} # All
      bench: []                   # Ordered components not currently displayed
      sidebars:
        - id: 5afa1264-4ce7-41d0-b7ea-2050e0d34b07
          name: Sidebar 1
          enabled: true
          side: right
          width: 260
          components: []          # Ordered component placements
    # Character layouts are inherited automatically and carry:
    # character_profile_id: <the character profile UUID>
```

The web Settings modal keeps desktop and mobile output sizes independent. The
mobile size accepts values from 6 through 40 CSS pixels; desktop output retains
its existing 8 through 40 range. Existing configurations without
`mobile_output_font_size` inherit their current `output_font_size` once, so an
upgrade does not unexpectedly change text size. The remaining `mobile_*`
fields are checkboxes. Mobile settings affect only the browser mobile layout;
the TUI and native Wails UI ignore them. The toolbar and tab selector default
to visible, while navigation hiding and command normalization default to
disabled. When the tab selector is hidden, its Menu button moves to the far
right of the mobile status row.

All other UI toggles are available via the Esc menu and persisted when you press Save.

### Layout and sidebars

The GUI and shared web client call displayable items **views** because the same
item can appear as a main tab or a sidebar section. Use **Esc → Layout** to
place each built-in or filtered text view in an ordered main-tab or sidebar
list. Views retain UUID configuration identities; sidebars can be added without a fixed limit,
named, reordered, enabled, placed left or right, and sized from 180–600 pixels.
Drag and drop reorders or moves a view live; every destination is an
ordered drop target. Placement changes save immediately. View UUIDs
remain an internal configuration identity and are not shown in the editor.
**All** always remains the first main tab.

The searchable **Bench** lists only built-in and filtered text views that
are not currently displayed. Drag a view from the Bench into Main or a
sidebar, or drag a placed view back to the Bench. Deleting a sidebar moves
its ordered view list to the Bench without moving anything into the
gameplay area or discarding sidebar height and collapse state. On wide screens
the Bench stays in a compact, independently scrolling column to the right of
the placement controls; it stacks below them on narrow screens. Every Bench
and placement card shows an explicit functional type, such as **Filtered
text**, **Status bars**, or **Action controls**, so views can be identified
without exposing UUIDs.

Every sidebar view has an independent 80–800 pixel expanded height and a
persisted collapsed state. Drag a column's inner edge or a view's lower edge to
resize it; double-clicking a column handle restores 260 pixels. The numeric
Layout controls provide the keyboard-accessible resizing path.

When the window becomes too narrow, Praetor temporarily collapses outer
sidebars in reverse profile order without changing the saved layout. A
collapsed sidebar remains on its configured side as a 30-pixel title rail; its
views are not rendered until its explicit **Expand** control is selected. Every
expanded sidebar likewise has an explicit **Collapse** control. Manual state is
saved with the character's layout, while width-driven collapse remains
temporary. The user receives a toast when an automatic collapse happens. The
**Views** drawer remains the normal sidebar surface on mobile. `Alt+S`
hides or restores all enabled, nonempty sidebars and the drawer together.

Existing `ui.gui_layout` configurations migrate into the global Default
display profile, preserving sidebar order, placement, sizes, and collapse state.
`gui_sidebar_width` becomes its width, `gui_minimap_height` becomes the Map
view's height, and existing Custom Tabs become tab-placed Custom Views in the
global Default character profile. Each non-default character receives an
independent layout inherited from the global Default. Inherited filtered-text
placements are remapped to that character's component UUIDs, while built-in
component UUIDs remain shared. Switching characters therefore switches both
content and placement without dropping tabs. The TUI
continues to use `display_mode`, `sidebar_width`, and `minimap_height`; GUI
layout edits do not rewrite those terminal settings.

`input_spellcheck` controls the native spellchecker for the command textarea.
On Linux, Praetor enables WebKitGTK spellchecking with the first usable locale
from `LANGUAGE`, `LC_ALL`, `LC_MESSAGES`, or `LANG` (falling back to `en_US`).
The Linux packages include the English Hunspell dictionary; source builds need
a Hunspell/Enchant dictionary installed for the selected locale.

### Custom Views

```yaml
character_profiles:
  profiles:
    - name: Default
      custom_views:
        - id: 1fc95886-1541-4db4-8a49-d30391439c65
          name: Combat
          visible: true
          echo_commands: false     # Route command echoes here (exclude-only views only)
          rules:
            - pattern: "Success:"
              include: true
              active: true
            - pattern: "You are no longer busy"
              include: true
              active: true
```

Each rule has:

- `pattern` — [shared variable-capable wildcard pattern](#variables-and-wildcard-patterns)
- `include` — `true` to include matching lines, `false` to exclude matching lines
- `active` — toggle the rule on/off

`echo_commands` applies only when the tab has no active include rules (i.e. it is exclude-only, including zero-rule catch-all tabs). When false, command echoes are not routed to the tab even though other non-excluded text is.

Create and configure these under **Esc → View Library → Filtered text views**.
New views begin on the **Layout** Bench, where they can be placed as main tabs
or sidebar sections. The legacy `custom_tabs` YAML key migrates once into the
Default character profile's `custom_views`; every new filtered view receives a
UUID that display profiles reference.

## Speech Colors

```yaml
speech_colors:
  - character: Apula
    style: cinnabar
    active: true
    include_think: true
  - character: Constantine
    style: oranges
    active: true
    include_ooc: true
  - character: A man in a hooded cloak
    style: rainbow
    active: true
```

`character` is a case-insensitive, whole-name pattern using the
[shared variable and wildcard rules](#variables-and-wildcard-patterns). For
example, `A * cloak`, `Apul?`, and `${speaker}` are all valid.

Each active rule colors the entire line when its character pattern matches. Set
`include_think` and/or `include_ooc` to also color that character's think-aloud
or OOC lines; both default to `false`. Styles come from the same catalog as
Colorwords, including alternating plural styles such as `oranges` and special
styles such as `rainbow`. Individual Colorwords within a colored line retain
their own colors.

Manage rules via Esc → Speech Colors. The picker searches partial color names
(`crim` finds Crimson) and expands exact family names (`red` lists the complete
Reds family). In the GUI or web client, right-click a recognized speech line and
choose **Set a speech color** to open the editor with that speaker pre-filled.

## Highlights

```yaml
highlights:
  - pattern: "rare item"
    style: gold                   # red, gold, green, blue
    active: true
```

Patterns use the [shared variable-capable wildcard syntax](#variables-and-wildcard-patterns).
Every non-overlapping consumed span is highlighted, including matches across
existing styled segments. Managed via Esc → Highlights.

## Wound Highlighting

```yaml
wound_highlights:
  enabled: false
  cuts: red
  bruises: purple
  punctures: blue
  burns: orange
```

Wound highlighting is opt-in and defaults off, including for existing users.
Enable it and choose a color family for each category in **Settings** in the
GUI/web client or **Esc → Wound Highlighting** in the TUI. Each family has five
automatic foreground shades; severity levels 4 and 5 are also bold.

Combat-result messages use the wiki-verified taxonomy:

| Severity | Cuts | Bruises / fractures | Punctures / wounds | Burns |
|----------|------|----------------------|--------------------|-------|
| 1 | shallow cut | small bruise | faint wound | minor burn |
| 2 | cut | bruise | puncture | burn |
| 3 | deep cut | ugly bruise | deep puncture | moderate burn |
| 4 | severe cut | major bruise | severe puncture | severe burn |
| 5 | devastating cut | fracture | gaping wound | not yet verified |

Character inspections use a separate vocabulary captured from retained game
logs. These provisional severity positions preserve the apparent
least-to-most-serious order. The verified subset is accepted for 0.6.0;
completing and correlating the catalogue remains
[follow-up work](release-0.6.0.md#wound-language-catalogue-provisional-accepted-for-060).

| Provisional severity | Cuts | Bruises | Punctures | Burns |
|----------------------|------|---------|-----------|-------|
| 1 | is scratched | is bruised | is punctured | TBD |
| 2 | is badly scratched | has a large bruise | is badly punctured | TBD |
| 3 | is slashed | has a large black bruise | is pierced | TBD |
| 4 | is slashed open | is badly bruised | TBD | TBD |
| 5 | TBD | is completely black and blue | TBD | TBD |

Matching is case-insensitive and colors the complete canonical wound phrase.
Combat matching requires a singular indefinite noun phrase such as `a deep
cut` or `an ugly bruise`. Character-inspection matching requires the observed
`His|Her <body part> is ...` or `His|Her <body part> has a ...` grammar and a
sentence-ending period. These constraints keep ambiguous text such as `cut the
rope`, scratched equipment, and bruise-colored tattoos unchanged.

Plurals, treatment modifiers, bleeding descriptions, unknown wound phrases,
the unverified fifth-degree burn combat phrase, and incomplete inspection or
healer vocabulary intentionally pass through unchanged until captured output
establishes their exact grammar.

Rendering precedence, from broadest to most specific, is: speech color,
Colorwords, wound phrase, configured highlight, then active search match. Wound
styling preserves the original text, segment boundaries, italics, and
underlining.

## Notifications

```yaml
notifications:
  desktop:
    allow_script_notifications: false # Permit Lua notify() desktop alerts and GUI toasts
    sound: false                   # Play the OS default sound for every notification
    health_below:
      enabled: true
      threshold: 25               # Notify when health drops below this %
    fatigue_below:
      enabled: false
      threshold: 10
    patterns:                     # Custom text pattern notifications
      - pattern: "rare drop"
        title: "Loot Alert"
        message: ""               # Empty = use matched text
        enabled: true
  discord:
    enabled: false
    webhook_url: ""               # Official HTTPS Discord webhook URL
    health: false
    fatigue: false
    patterns: false
    scripts: false
```

Desktop notifications use the system's native notification mechanism
(`notify-send` on Linux, `osascript` on macOS, PowerShell toast on Windows).
`sound` is a single global switch for notification audio. When enabled, every
desktop notification requests the OS-managed default alert sound; when
disabled, Praetor suppresses notification sounds. System volume, notification
preferences, and Do Not Disturb settings still take precedence.

`allow_script_notifications` is off by default. Enable it to permit Lua
scripts' `notify()` calls to create desktop alerts and in-app notification
toasts. Health, fatigue, and text-pattern notifications remain controlled by
their own settings.

Text `pattern` values use the [shared variable-capable wildcard syntax](#variables-and-wildcard-patterns).
`title` and `message` are variable-capable output templates. Empty resolved
values retain the defaults shown above.

Discord delivery is optional and disabled by default. Paste an official Discord
webhook URL in **Notifications**, select the categories to forward, and use
**Save and send test** to verify it. Discord receives the same already-matched
health, fatigue, and text-pattern alerts as the local destination; `scripts`
forwards Lua `notify()` calls when **Allow Script Notifications** is also on.
Delivery runs asynchronously with a five-second timeout and cannot block game
processing. Messages suppress Discord mentions, so game text containing
`@everyone`, `@here`, or a role name cannot ping a server.

The webhook field is password-masked, its URL is excluded from errors and
logs, and saving one restricts `config.yaml` to the current OS user. Treat the
URL as a credential: anyone who obtains it can post to its Discord channel.

## Logging

```yaml
logging:
  app:
    level: info                   # debug, info (default), warn, error
    max_size_mb: 5                # Size of each app-log segment
    retain: false                 # Keep dated app-log segments permanently
  session:
    enabled: true                 # Record game session transcripts
    path: ""                      # Empty = ~/.config/praetor/logs/
```

- **App logs** normally use `~/.local/state/praetor/tec.log` with one
  size-rotated `tec.log.1` backup. When `retain` is enabled, each
  application start creates `tec_YYYY-MM-DD_HH-MM-SS.log`; reaching
  `max_size_mb` opens another collision-safe dated/suffixed segment. Praetor
  never deletes retained segments.
- **Session logs** record timestamped game text to `~/.config/praetor/logs/` (or the configured path).

Session-log settings are available via Esc → Game Logs and Esc → Log Location.
The desktop/web Settings dialog also provides **Retain application logs**. That
setting changes the application-log writer at process startup, so restart
Praetor after changing it.

### What the app log records at each level

The app log level controls how much detail the current `tec.log` or retained
`tec_*.log` captures:

- **`info` (default)** — lifecycle and operational messages (connect/disconnect,
  auth results, mode changes, errors). The game transcript and your typed input
  are **not** recorded here, so the app log is not a second hidden transcript.
- **`debug`** — everything at `info` plus the full received/sent traffic
  (`[RECV:*]`/`[SEND:*]`). Use this only when diagnosing a problem: it includes
  everything you type, which can contain an accidental password paste. Handshake
  `SECRET` lines are always redacted.
- **`warn`/`error`** — progressively quieter; note these hide the operational
  `info` messages that are useful for support.

Temporary queue diagnostics for the responsiveness investigation are enabled at
`info`: look for `[QUEUE:METRICS]` in the application log. A connected command
drainer samples every five seconds, logs only changed snapshots, and flushes a
final snapshot when it stops. No command text is included in these summaries.

Each `queue` ID identifies one queue within the running process. Counts and
millisecond totals are cumulative for its lifetime, including reconnects; use
differences between snapshots and `elapsed_ms` to calculate rates. `depth` is
waiting commands, excluding `in_flight` (a dequeued command sleeping or sending).
`peak` is the highest waiting depth observed, including between samples.
`admitted`, `dequeued`, `sent`, `cancelled`, `failed`, and `cleared` track the
command lifecycle. Drop counts (`duplicate`, `full`, `full_priority`, `evicted`)
include every event even when the existing drop messages are rate limited.

Timing totals cover commands whose send attempt finished or was cancelled:
`backlog_ms` is admission-to-dequeue waiting; `pacing_ms` is actual time spent in
the command's delay; `interval_wait_ms` is the additional minimum-gap wait;
`send_ms` is the network write duration (not server acknowledgement); `total_ms`
is admission-to-outcome time. `max_backlog_ms` and `max_total_ms` retain the
worst observations. Divide totals by `sent + cancelled + failed` for averages.
Successful sends also have dedicated admission-to-execution measurements:
`enqueue_to_send_ms` is their cumulative latency, with `avg_enqueue_to_send_ms`,
`max_enqueue_to_send_ms`, and `last_enqueue_to_send_ms` reporting the average,
worst, and most recent value. This clock starts when the item enters the queue
and ends when its network write completes, including all backlog and pacing
waits. Cancelled, failed, cleared, and evicted items do not enter these metrics.
Execution here means sending to the game, not confirmation that the game has
processed the command.

These diagnostics cover the Lua command queue, not typed `;;`/`&&` chains,
`/send`, or `/play`, which use separate sending paths. To preserve a longer
capture, enable **Logging → Retain application logs** before the next launch.

The **session transcript** (Esc → Game Logs) is the user-controlled game log and
is unaffected by the app log level — it records exactly as configured.

Retained application logs are created with owner-only permissions (`0600`).
At debug level they are substantially more sensitive than session transcripts.
Retention is deliberately opt-in and has no age or space limit:
monitor the state volume, include the files in backups only when intended, and
delete or archive them under an external policy if disk growth becomes a
concern. Existing `tec.log`/`.1` files are left in place when retained mode is
enabled, and retained files are not collapsed back into `tec.log` when it is
disabled.

## Transport security

Praetor always tries the configured WebSocket endpoint first. If its connection
fails, it automatically tries the legacy raw TCP endpoint at
`server.host:server.fallback_tcp_port` (default port `6730`). The TCP fallback
is never used as the starting transport. It uses TEC's legacy Orchil handshake
and sends game traffic without encryption, including when the preferred
WebSocket is configured as `wss`.

The default `server.protocol: ws` and the game's `login_url` determine whether
the preferred transport is encrypted:

- `ws://` sends the session cookies, the MD5 handshake, and all game traffic in
  the clear; an `http://` login URL POSTs your password unencrypted.
- `wss://` (and an `https://` login URL) are fully supported and recommended
  **if the game server offers TLS**.

Praetor logs a startup warning when it actually uses the cleartext TCP fallback.
It also logs a startup warning for each configured cleartext setting but does
not force a change — the shipped default is `ws://` because the server may not
support TLS.
Switch `server.protocol` to `wss` (and `login_url` to `https://…`) if the server
accepts it.

## Updates

```yaml
updates:
  check: true                     # GUI: check GitHub releases at startup
```

When enabled, the desktop GUI makes a single anonymous request to the GitHub
releases API shortly after launch and shows a toast if a newer version exists.
Nothing is downloaded or installed automatically, and failures are silent.
Toggleable in the GUI under Settings → "Check for updates on startup".

## Onboarding

```yaml
onboarding:
  welcome_shown: false             # Internal one-time GUI welcome marker
```

On a new installation, Praetor sets this to `true` when the first successful
GUI login displays the welcome popup. The popup links to the Praetor overview,
guide, and scripts wiki pages; it never opens a page until the user clicks a
link. Existing configs that predate this setting are treated as already
welcomed so an upgrade does not trigger the popup. The GUI-only `/guide`
command reopens the same popup without changing this marker.

## File Locations

| Data | Location |
|------|----------|
| Config | `~/.config/praetor/config.yaml` |
| Scripts (default) | `~/.config/praetor/scripts/` |
| Session logs | `~/.config/praetor/logs/` |
| Exports | `~/.config/praetor/exports/` |
| Notes | `~/.config/praetor/notes/` |
| App logs | `~/.local/state/praetor/tec.log` and `.1`, or retained `tec_YYYY-MM-DD_HH-MM-SS*.log` |
| Persistent state | `~/.local/share/praetor/persistent_state.json` |
| Credentials | System keyring, or an explicitly configured encrypted file under the state directory |
| Automatic web TLS | `~/.local/state/praetor/tls/praetor-web-self-signed.{crt,key}` |

## How the config file is written

The GUI and TUI save `config.yaml` **atomically**: the new content is written to
a temporary file in the same directory and then renamed over the original, so a
crash or power loss mid-save never leaves a truncated file that fails to load.
The file's permissions are preserved across saves.

Two caveats:

- **Comments and unknown keys are not preserved.** A UI-triggered save marshals
  the known settings and rewrites the file, so hand-written comments and any
  keys praetor doesn't recognize are dropped. Edit `config.yaml` by hand only
  while the app is closed if you want to keep comments.
- **Multi-instance play is last-writer-wins.** Running one instance per
  character is supported, but if two instances save the shared `config.yaml`,
  the last save wins. The atomic write guarantees the file is never *torn*, only
  that the later writer's version replaces the earlier one.
