package client

import (
	"context"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	neturl "net/url"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cyber-godzilla/praetor/internal/commandinput"
	"github.com/cyber-godzilla/praetor/internal/config"
	"github.com/cyber-godzilla/praetor/internal/engine"
	"github.com/cyber-godzilla/praetor/internal/protocol"
	"github.com/cyber-godzilla/praetor/internal/session"
	"github.com/cyber-godzilla/praetor/internal/textutil"
	"github.com/cyber-godzilla/praetor/internal/types"
	"github.com/cyber-godzilla/praetor/internal/wiki"
)

// Settings holds user-configurable client settings.
type Settings struct {
	EchoTyped  bool // echo commands the user types
	EchoScript bool // echo commands sent by Lua scripts
}

type inputContinuation struct {
	chain    *inputChain
	commands []commandinput.Command
	reaction *inputReaction
}

// inputReaction is a live $(wait-for ...) or $(repeat ...) step. Repeat steps
// also occupy one slot in inputWaiters while waiting to consume an unbusy line.
type inputReaction struct {
	chain           *inputChain
	commands        []commandinput.Command
	match           string
	matchCondition  *commandinput.ValueCondition
	cancel          string
	cancelCondition *commandinput.ValueCondition
	repeat          string
	repeatTemplate  string
	valuesArmed     bool
	timeout         time.Duration
	done            chan struct{}
	attempts        int
	max             int
	count           int
}

// inputChain owns one typed line with commands or $() controls still pending.
// Closing cancel wakes timers and post-unbusy waits immediately; membership in
// inputChains is the authoritative active/queued state exposed to the GUI.
type inputChain struct {
	id             uint64
	sess           *session.Session
	semicolonDelay time.Duration
	unbusyDelay    time.Duration
	cancel         chan struct{}
	total          int
	step           int
	state          string
	detail         string
	duration       time.Duration
	deadline       time.Time
	attempts       int
	maxAttempts    int
}

// InputChainStatus is the GUI-facing snapshot of the oldest active typed
// command chain. Chains may run concurrently; Chains reports the aggregate.
type InputChainStatus struct {
	Active      bool   `json:"active"`
	Chains      int    `json:"chains"`
	Step        int    `json:"step"`
	Total       int    `json:"total"`
	State       string `json:"state"`
	Detail      string `json:"detail,omitempty"`
	DurationMS  int64  `json:"durationMs,omitempty"`
	RemainingMS int64  `json:"remainingMs,omitempty"`
	Attempts    int    `json:"attempts,omitempty"`
	MaxAttempts int    `json:"maxAttempts,omitempty"`
}

// inputUnbusyMessages mirrors praetor-scripts/lib_strings.lua. Keep this as a
// slice: TEC has several ordinary responses that end roundtime, and new ones
// can be added without changing the && scheduler.
var inputUnbusyMessages = []string{
	"You are no longer busy.",
	"You are no longer stunned.",
	"You wield",
	"You grab onto",
	"You are already wielding",
	"You successfully train to rank",
	"You stop walking",
}

// Client is the top-level orchestrator that wires session, engine, protocol,
// and notification subsystems together.
type Client struct {
	Config     *config.Config
	Session    *session.Session
	Engine     *engine.Engine
	Creds      session.CredentialStore
	Settings   Settings
	settingsMu sync.RWMutex

	events         chan types.Event
	cancelRun      chan struct{} // cancels this connection's listener + drainer
	userDisconnect bool          // set by Disconnect so Run reports a user logout
	cancelMu       sync.Mutex    // guards cancelRun and userDisconnect

	// sessMu guards concurrent access to the Session pointer. A reconnect
	// reassigns it while the previous connection's goroutines may still be
	// reading it, so all production reads/writes go through session()/setSession.
	sessMu sync.Mutex

	// htmlIndent tracks <ul> nesting across protocol lines for indentation.
	htmlIndent int

	// ignore drops lines from listed OOC accounts / Think characters.
	// It is hot-swappable via SetIgnoreOOC / SetIgnoreThink.
	ignore *IgnoreFilter

	// inputVariables is a hot-swappable snapshot used for user-authored text:
	// typed input, action sets, and /send files. Script sends, play scripts, and
	// direct UI controls bypass it.
	inputMu             sync.RWMutex
	inputVariables      map[string]string
	inputVariableSaver  func(map[string]string) error
	inputVariableSetMu  sync.Mutex
	liveValueMu         sync.RWMutex
	liveValues          map[string]string
	inputChainMu        sync.Mutex
	inputChains         map[*inputChain]struct{}
	inputWaiters        []*inputContinuation
	inputReactions      []*inputReaction
	inputChainSeq       uint64
	semicolonDelayNanos atomic.Int64
	unbusyDelayNanos    atomic.Int64

	// Auth values returned by Login. The account username is needed by the
	// legacy TCP fallback; authUser is the HTTP session cookie used by WebSocket.
	authUsername   string
	authUser       string
	authPassCookie string
	legacyTCP      bool

	// handshakeDone is set once the SKOOT auth handshake has run for this
	// connection. After that, a game line that happens to start "SECRET " is
	// passed through as text instead of being consumed as another handshake.
	// Touched only from the single Run line-loop goroutine.
	handshakeDone bool

	// openURL launches an external URL. Overridable in tests; defaults to opening
	// the system browser asynchronously.
	openURL func(string)

	// desktopNotify launches the platform notification. Overridable in tests.
	desktopNotify func(title, message string, sound bool)
	discordNotify *DiscordNotifier

	// Script notification preferences are hot-swappable from the settings UI.
	// Atomics keep Lua notify callbacks race-free while settings are saved.
	allowScriptNotifications atomic.Bool
	notificationSound        atomic.Bool

	// Status snapshots contain the full metrics history. Revisions let the hot
	// per-line path skip rebuilding that snapshot when Lua changed nothing.
	statusMu              sync.Mutex
	statusStateRevision   uint64
	statusMetricsRevision uint64
}

// NewClient creates a fully wired Client. Pass scriptDirs for the
// Lua engine, and a CredentialStore for auth.
func NewClient(cfg *config.Config, scriptDirs []string, dataDir string, creds session.CredentialStore) (*Client, error) {
	sources := make([]engine.LuaSource, 0, len(scriptDirs))
	for _, dir := range scriptDirs {
		sources = append(sources, engine.LuaSource{Path: dir, Trust: engine.LuaTrustTrusted})
	}
	return NewClientWithSources(cfg, sources, dataDir, creds)
}

func NewClientWithSources(cfg *config.Config, sources []engine.LuaSource, dataDir string, creds session.CredentialStore) (*Client, error) {
	eng, err := engine.NewEngineWithSources(sources, cfg, dataDir)
	if err != nil {
		return nil, fmt.Errorf("creating engine: %w", err)
	}

	defaultProfile := cfg.DefaultCharacterProfile()
	c := &Client{
		Config:         cfg,
		Session:        session.New(),
		Engine:         eng,
		Creds:          creds,
		Settings:       Settings{EchoTyped: true, EchoScript: true},
		events:         make(chan types.Event, 256),
		ignore:         NewIgnoreFilter(),
		inputVariables: cloneVariables(defaultProfile.Variables),
		liveValues:     make(map[string]string),
		openURL:        func(u string) { go OpenBrowser(u) },
		desktopNotify:  sendDesktopNotification,
	}
	c.ignore.SetVariables(c.inputVariables)
	c.allowScriptNotifications.Store(cfg.Notifications.Desktop.AllowScriptNotifications)
	c.notificationSound.Store(cfg.Notifications.Desktop.ScriptSound)
	c.SetSemicolonDelay(time.Duration(cfg.Commands.SemicolonDelayMS) * time.Millisecond)
	c.SetUnbusyDelay(time.Duration(cfg.Commands.UnbusyDelayMS) * time.Millisecond)
	eng.SetNotifyHandler(c.sendNotification)
	eng.SetPraetorScriptHandler(c.SendInput)
	eng.SetVariableHandlers(c.inputVariable, c.setInputVariable)
	return c, nil
}

// Events returns a read-only channel of game events for the TUI.
func (c *Client) Events() <-chan types.Event {
	return c.events
}

// PendingEvents reports events accepted by the core but not yet taken by its
// frontend bridge. It is used only for ordered shutdown diagnostics/draining.
func (c *Client) PendingEvents() int { return len(c.events) }

// Echo settings are read by socket/drainer goroutines and changed live by UI
// goroutines. Keep all concurrent access behind these methods.
func (c *Client) SetEchoTyped(enabled bool) {
	c.settingsMu.Lock()
	c.Settings.EchoTyped = enabled
	c.settingsMu.Unlock()
}

func (c *Client) EchoTyped() bool {
	c.settingsMu.RLock()
	defer c.settingsMu.RUnlock()
	return c.Settings.EchoTyped
}

func (c *Client) SetEchoScript(enabled bool) {
	c.settingsMu.Lock()
	c.Settings.EchoScript = enabled
	c.settingsMu.Unlock()
}

func (c *Client) EchoScript() bool {
	c.settingsMu.RLock()
	defer c.settingsMu.RUnlock()
	return c.Settings.EchoScript
}

// session returns the current Session pointer under the guard.
func (c *Client) session() *session.Session {
	c.sessMu.Lock()
	defer c.sessMu.Unlock()
	return c.Session
}

// setSession replaces the current Session pointer under the guard.
func (c *Client) setSession(s *session.Session) {
	c.inputChainMu.Lock()
	c.sessMu.Lock()
	c.Session = s
	c.sessMu.Unlock()
	// A chain belongs to the connection that sent its first command. Replacing
	// the session cancels both && waiters and ;; timers so neither can send onto
	// the next connection.
	for chain := range c.inputChains {
		close(chain.cancel)
	}
	for _, reaction := range c.inputReactions {
		close(reaction.done)
	}
	c.inputChains = nil
	c.inputWaiters = nil
	c.inputReactions = nil
	c.inputChainMu.Unlock()
}

// SetIgnoreOOC replaces the OOC ignorelist (account names).
func (c *Client) SetIgnoreOOC(names []string) {
	c.ignore.SetOOC(names)
}

// SetIgnoreThink replaces the Think ignorelist (character names).
func (c *Client) SetIgnoreThink(names []string) {
	c.ignore.SetThink(names)
}

// SetInputVariables replaces the typed-input variable snapshot. The copy keeps
// command expansion race-free while the GUI persists a newly edited map.
func (c *Client) SetInputVariables(variables map[string]string) {
	cloned := cloneVariables(variables)
	c.inputMu.Lock()
	c.inputVariables = cloned
	c.inputMu.Unlock()
	c.ignore.SetVariables(cloned)
}

// SetInputVariableSaver installs the frontend-owned persistence hook used by
// /set-variable and PraetorScript variable directives. The client owns the
// live snapshot; the frontend owns where configuration is saved.
func (c *Client) SetInputVariableSaver(saver func(map[string]string) error) {
	c.inputMu.Lock()
	c.inputVariableSaver = saver
	c.inputMu.Unlock()
}

func (c *Client) inputVariableSnapshot() map[string]string {
	c.inputMu.RLock()
	defer c.inputMu.RUnlock()
	return cloneVariables(c.inputVariables)
}

func (c *Client) liveValueSnapshot() map[string]string {
	c.liveValueMu.RLock()
	defer c.liveValueMu.RUnlock()
	values := make(map[string]string, len(c.liveValues))
	for name, value := range c.liveValues {
		values[name] = value
	}
	return values
}

func (c *Client) updateLiveValues(ev *types.SKOOTUpdateEvent) bool {
	c.liveValueMu.Lock()
	defer c.liveValueMu.Unlock()
	changed := false
	for name, value := range map[string]*int{
		"my.health":      ev.Health,
		"my.fatigue":     ev.Fatigue,
		"my.encumbrance": ev.Encumbrance,
		"my.satiation":   ev.Satiation,
	} {
		if value == nil {
			continue
		}
		text := strconv.Itoa(*value)
		if previous, ok := c.liveValues[name]; !ok || previous != text {
			c.liveValues[name] = text
			changed = true
		}
	}
	return changed
}

func (c *Client) clearLiveValues() {
	c.liveValueMu.Lock()
	clear(c.liveValues)
	c.liveValueMu.Unlock()
}

func (c *Client) inputVariable(name string) (string, bool) {
	c.inputMu.RLock()
	defer c.inputMu.RUnlock()
	value, ok := c.inputVariables[name]
	return value, ok
}

func (c *Client) setInputVariable(name, value string) error {
	if !config.ValidVariableName(name) {
		return fmt.Errorf("invalid variable name %q", name)
	}
	c.inputVariableSetMu.Lock()
	defer c.inputVariableSetMu.Unlock()

	return c.setInputVariableLocked(name, value)
}

func (c *Client) addInputVariable(name string, amount float64) error {
	c.inputVariableSetMu.Lock()
	defer c.inputVariableSetMu.Unlock()

	c.inputMu.RLock()
	raw, ok := c.inputVariables[name]
	c.inputMu.RUnlock()
	if !ok {
		return fmt.Errorf("variable %q does not exist", name)
	}
	current, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(current) || math.IsInf(current, 0) {
		return fmt.Errorf("variable %q does not contain a finite number", name)
	}
	value := current + amount
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fmt.Errorf("adding to variable %q produced a non-finite number", name)
	}
	return c.setInputVariableLocked(name, strconv.FormatFloat(value, 'f', -1, 64))
}

// setInputVariableLocked persists and publishes a variable mutation while
// inputVariableSetMu serializes it with every other read-modify-write update.
func (c *Client) setInputVariableLocked(name, value string) error {
	c.inputMu.RLock()
	variables := cloneVariables(c.inputVariables)
	saver := c.inputVariableSaver
	c.inputMu.RUnlock()
	variables[name] = value
	if saver != nil {
		if err := saver(cloneVariables(variables)); err != nil {
			return err
		}
	}
	c.SetInputVariables(variables)
	c.emit(types.InputVariableSetEvent{Name: name, Value: value})
	return nil
}

// ExpandInputVariables substitutes current ${name} values and
// ${name:fallback} defaults without interpreting command separators.
// Multi-line input and /send use this path; Lua and play-script output
// deliberately do not.
func (c *Client) ExpandInputVariables(input string) (string, error) {
	return commandinput.ExpandVariables(input, c.inputVariableSnapshot())
}

// SetScriptNotificationPreferences applies script-notification settings live.
func (c *Client) SetScriptNotificationPreferences(allow, sound bool) {
	c.allowScriptNotifications.Store(allow)
	c.notificationSound.Store(sound)
}

// SetDesktopNotificationHandler replaces native notification delivery. Passing
// nil is appropriate for the headless web server, where NotificationEvents are
// projected to authenticated browsers instead of the server desktop.
func (c *Client) SetDesktopNotificationHandler(fn func(title, message string, sound bool)) {
	c.desktopNotify = fn
}

// SetDiscordNotifier installs the shared Discord destination used by Lua
// notify() calls. Rule-based notifications are routed by DesktopNotifier.
func (c *Client) SetDiscordNotifier(notifier *DiscordNotifier) {
	c.discordNotify = notifier
}

func cloneVariables(variables map[string]string) map[string]string {
	cloned := make(map[string]string, len(variables))
	for name, value := range variables {
		cloned[name] = value
	}
	return cloned
}

// Login performs HTTP login and stores the session cookies for auth.
// It uses the raw password to get a server-generated pass cookie token.
// Credentials are NOT automatically saved — the caller decides whether to persist them.
func (c *Client) Login(username, password string) error {
	userCookie, passCookie, err := session.HTTPLogin(
		c.Config.Server.LoginURL, username, password,
	)
	if err != nil {
		return fmt.Errorf("HTTP login: %w", err)
	}
	c.authUser = userCookie
	c.authPassCookie = passCookie
	c.authUsername = username
	c.legacyTCP = false
	c.Engine.SetUsername(username)
	return nil
}

// Connect tries the preferred WebSocket transport first. It uses TEC's legacy
// raw TCP protocol only when the WebSocket connection cannot be established.
func (c *Client) Connect() error {
	if c.authUser == "" || c.authPassCookie == "" || c.authUsername == "" {
		return fmt.Errorf("not authenticated — call Login() first")
	}
	c.legacyTCP = false
	if err := c.ConnectWebSocket(); err == nil {
		return nil
	} else {
		log.Printf("[CLIENT] WARNING: WebSocket unavailable (%v); trying unencrypted legacy TCP fallback", err)
		websocketErr := err

		address := net.JoinHostPort(c.Config.Server.Host, strconv.Itoa(c.Config.Server.FallbackTCPPort))
		s := session.New()
		if err := s.ConnectTCP(address, "SKOTOS Orchil 0.2.3/n"); err != nil {
			return fmt.Errorf("WebSocket connection failed (%v); legacy TCP fallback to %s failed: %w", websocketErr, address, err)
		}
		c.setSession(s)
		c.legacyTCP = true

		// TECElite sends these as separate lines one second apart after the
		// Orchil identifier. Preserve that ordering and pacing for compatibility.
		messages := session.BuildAuthMessages(strings.ToLower(c.authUsername), c.authPassCookie, "NONE")
		for _, message := range messages {
			time.Sleep(time.Second)
			if err := s.Send(message); err != nil {
				s.Close()
				return fmt.Errorf("legacy TCP fallback connected but authentication could not be sent: %w", err)
			}
		}
		log.Printf("[CLIENT] Connected using legacy TCP fallback at %s", address)
		c.emit(types.NotificationEvent{
			Title:   "Connection fallback",
			Message: "The WebSocket connection was unavailable, so Praetor connected using legacy TCP on port " + strconv.Itoa(c.Config.Server.FallbackTCPPort) + ". This connection is unencrypted.",
		})
		return nil
	}
}

// ConnectWebSocket opens the WebSocket connection using cookies from a
// prior Login() call. Call Login() first.
func (c *Client) ConnectWebSocket() error {
	if c.authUser == "" || c.authPassCookie == "" {
		return fmt.Errorf("not authenticated — call Login() first")
	}

	wsURL := fmt.Sprintf("%s://%s:%d/tec",
		c.Config.Server.Protocol,
		c.Config.Server.Host,
		c.Config.Server.Port,
	)

	cookies := []*http.Cookie{
		{Name: "user", Value: c.authUser},
		{Name: "pass", Value: c.authPassCookie},
	}

	s := session.New()
	if err := s.Connect(wsURL, cookies); err != nil {
		s.Close()
		return err
	}
	c.setSession(s)
	return nil
}

// Run is the main loop: reads lines from the session, processes each one,
// and emits events. It blocks until the session's Lines channel closes.
func (c *Client) Run() {
	// Fresh connection: reset the HTML indent tracker (owned solely by this
	// goroutine via processLine), the handshake state, and any stale
	// user-disconnect flag.
	c.htmlIndent = 0
	c.handshakeDone = c.legacyTCP

	sess := c.session()

	// Drop anything the engine queued while offline (between the previous
	// disconnect and now): those commands must not burst onto a fresh login.
	c.Engine.Queue().Clear()
	c.clearInputChains(sess)
	c.clearLiveValues()

	c.cancelMu.Lock()
	c.userDisconnect = false
	if c.cancelRun != nil {
		close(c.cancelRun)
	}
	c.cancelRun = make(chan struct{})
	done := c.cancelRun
	c.cancelMu.Unlock()

	// Announce the connection only after the lifecycle state (userDisconnect
	// reset, cancelRun) is set up. Emitting earlier let a Disconnect() that
	// raced the consumer of this event have its userDisconnect flag clobbered by
	// the reset above, mislabeling a user logout as a dropped connection.
	c.emit(types.ConnectedEvent{})

	// The listener and drainer are joined at teardown (below) so no goroutine from
	// this connection can outlive it — a lingering drainer sharing the queue with
	// a reconnected session could otherwise consume and lose its commands.
	var wg sync.WaitGroup

	// Listen for Lua-initiated mode changes and forward them as events.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case mc, ok := <-c.Engine.ModeChanges():
				if !ok {
					return
				}
				c.emitOrStop(types.ModeChangeEvent{NewMode: mc.NewMode, PrevMode: mc.PrevMode}, done)
				c.emitStatusUpdate()
			case <-done:
				return
			}
		}
	}()

	// One long-lived drainer owns command sending for this connection: it paces
	// min-interval locally, preserves FIFO order, and drains on enqueue (so timer
	// sends go out on an idle link). It stops when done closes.
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.drainLoop(sess, done)
	}()

	for line := range sess.Lines() {
		c.processLine(line)
	}

	// The line loop exited for some reason — a user Disconnect or an involuntary
	// drop. Tear down this connection's world so nothing from the old session
	// leaks into a reconnect: stop the listener + drainer, and drop any commands
	// the still-running engine queued while offline (they must not be transmitted
	// onto the next login). Guard against double-close: Disconnect may already
	// have closed and nil'd cancelRun.
	c.cancelMu.Lock()
	userInitiated := c.userDisconnect
	if c.cancelRun == done {
		close(c.cancelRun)
		c.cancelRun = nil
	}
	c.cancelMu.Unlock()

	// Join the listener + drainer before finalizing: once Run returns, the shell
	// may reconnect and start a new Run on the shared queue, so this connection's
	// goroutines must be fully stopped first.
	wg.Wait()

	c.Engine.Queue().Clear()
	c.clearInputChains(sess)
	c.clearLiveValues()

	reason := "connection closed"
	if userInitiated {
		reason = "" // user-initiated logout — no banner on the bootup screen
	}
	c.emit(types.DisconnectedEvent{Reason: reason})
}

// Disconnect performs a user-initiated logout: it flags the disconnect as
// user-initiated (so Run emits an empty reason), cancels the ModeChanges
// listener, closes the WebSocket, and resets engine state so a subsequent
// connection starts fresh. Safe to call when already disconnected.
func (c *Client) Disconnect() {
	c.cancelMu.Lock()
	c.userDisconnect = true
	if c.cancelRun != nil {
		close(c.cancelRun)
		c.cancelRun = nil
	}
	c.cancelMu.Unlock()

	// Close the socket; this unblocks Run()'s read loop, which emits the
	// DisconnectedEvent with the empty (logout) reason.
	sess := c.session()
	c.clearInputChains(sess)
	c.clearLiveValues()
	sess.Close()

	// Reset the engine to a clean slate for the next session: switching to the
	// default mode cancels timers, clears per-mode state, ends the metric
	// session, and drains the command queue; then wipe metrics history.
	c.Engine.SetMode("disable", nil)
	c.Engine.Metrics().Reset()
}

// SendCommand handles user input. Strings starting with "/" are interpreted
// as local commands; everything else is sent to the game server.
func (c *Client) SendCommand(input string) {
	_ = c.sendCommand(c.session(), input)
}

// sendCommand is SendCommand bound to a particular connection. Delayed input
// chains capture the active session when invoked so their remaining commands
// cannot leak into a later reconnect.
func (c *Client) sendCommand(sess *session.Session, input string) error {
	if strings.HasPrefix(input, "/") {
		log.Printf("[SEND:CMD] %s", input)
		if err := c.validateLocalCommand(input); err != nil {
			log.Printf("[CLIENT] %v", err)
			return err
		}
		if err := c.handleLocalCommand(input); err != nil {
			log.Printf("[CLIENT] %v", err)
			return err
		}
		return nil
	}
	log.Printf("[SEND:GAME] %s", input)
	sendErr := sess.Send(input)
	if sendErr != nil {
		log.Printf("[CLIENT] send error: %v", sendErr)
	} else {
		c.emit(types.GameCommandSentEvent{Command: input})
	}

	// Echo the sent command in the output pane as italic text.
	if c.EchoTyped() {
		c.emit(types.GameTextEvent{
			Styled: []types.StyledSegment{{
				Text:   input,
				Italic: true,
			}},
			Timestamp: time.Now(),
			IsEcho:    true,
		})
	}
	return sendErr
}

// InputCommandDelay is the default delay between commands separated by ;; in
// one input line. It remains exported for callers that need the default.
const InputCommandDelay = time.Duration(config.DefaultSemicolonDelayMS) * time.Millisecond

// SetSemicolonDelay applies the delay used by newly submitted ;; chains.
func (c *Client) SetSemicolonDelay(delay time.Duration) {
	if delay <= 0 {
		delay = InputCommandDelay
	}
	c.semicolonDelayNanos.Store(int64(delay))
}

// SemicolonDelay returns the delay used by newly submitted ;; chains.
func (c *Client) SemicolonDelay() time.Duration {
	delay := time.Duration(c.semicolonDelayNanos.Load())
	if delay <= 0 {
		return InputCommandDelay
	}
	return delay
}

// SetUnbusyDelay applies the post-response delay used by newly submitted &&
// chains. Zero preserves the former immediate-dispatch behavior.
func (c *Client) SetUnbusyDelay(delay time.Duration) {
	if delay < 0 {
		delay = 0
	}
	c.unbusyDelayNanos.Store(int64(delay))
}

// UnbusyDelay returns the post-response delay used by newly submitted &&
// chains.
func (c *Client) UnbusyDelay() time.Duration {
	return time.Duration(c.unbusyDelayNanos.Load())
}

// SendInput processes one single-line command submitted by a user. It expands
// saved ${name} / ${name:fallback} variables, ;; and && separators, and $()
// control steps atomically before sending any result. Saved variables are
// snapshotted afresh for every call; read-only ${my.*} values resolve when each
// step executes. Generated commands skip saved-variable expansion, so values
// cannot recurse or inject syntax.
func (c *Client) SendInput(input string) error {
	variables := c.inputVariableSnapshot()
	commands, err := commandinput.Expand(input, variables)
	if err != nil {
		return err
	}
	if len(commands) == 0 {
		return nil
	}
	// Validate every local command before dispatching the first command. This
	// keeps Action-set chains atomic: a later invalid /mode cannot fail only
	// after earlier game commands have already been sent.
	for _, command := range commands {
		if command.Kind == commandinput.KindRepeat && strings.HasPrefix(command.Text, "/") {
			return fmt.Errorf("repeat requires a game command, not a local slash command")
		}
		if command.Kind == commandinput.KindSend {
			if err := c.validateLocalCommand(command.Text); err != nil {
				return err
			}
		}
	}

	sess := c.session()
	if len(commands) == 1 && commands[0].Kind == commandinput.KindSend {
		resolved, err := commandinput.ResolveLiveCommand(commands[0], c.liveValueSnapshot())
		if err != nil {
			return fmt.Errorf("resolving live PraetorScript value: %w", err)
		}
		return c.sendCommand(sess, resolved.Text)
	}
	chain := c.startInputChain(sess, len(commands))
	if chain == nil {
		return nil
	}
	return c.dispatchInputCommand(chain, commands)
}

// validateLocalCommand checks local commands whose execution can invalidate
// client state. Other slash commands retain their existing command-specific
// handling and diagnostics.
func (c *Client) validateLocalCommand(input string) error {
	if !strings.HasPrefix(input, "/") {
		return nil
	}
	parts, err := commandinput.SplitWords(input)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return nil
	}
	switch strings.ToLower(parts[0]) {
	case "/mode", "/sm":
		if len(parts) < 2 {
			return fmt.Errorf("/mode requires a mode name")
		}
		mode := parts[1]
		if !strings.EqualFold(mode, "disable") && !c.Engine.HasMode(mode) {
			return fmt.Errorf("unknown mode %q", mode)
		}
	case "/set-variable", "/set-var":
		if len(parts) < 3 {
			return fmt.Errorf("/set-variable requires a name and value")
		}
		if !config.ValidVariableName(parts[1]) {
			return fmt.Errorf("invalid variable name %q", parts[1])
		}
	}
	return nil
}

func (c *Client) startInputChain(sess *session.Session, total int) *inputChain {
	chain := &inputChain{
		sess:           sess,
		semicolonDelay: c.SemicolonDelay(),
		unbusyDelay:    c.UnbusyDelay(),
		cancel:         make(chan struct{}),
		total:          total,
		state:          "starting",
	}
	c.inputChainMu.Lock()
	defer c.inputChainMu.Unlock()
	if c.session() != sess {
		return nil
	}
	if c.inputChains == nil {
		c.inputChains = make(map[*inputChain]struct{})
	}
	c.inputChainSeq++
	chain.id = c.inputChainSeq
	c.inputChains[chain] = struct{}{}
	return chain
}

func (c *Client) scheduleInputCommands(chain *inputChain, commands []commandinput.Command) {
	if len(commands) == 0 {
		c.finishInputChain(chain)
		return
	}
	switch commands[0].Wait {
	case commandinput.WaitDelay:
		c.setInputChainStatus(chain, chain.total-len(commands)+1, "pacing", "", chain.semicolonDelay, 0, 0)
		go func() {
			timer := time.NewTimer(chain.semicolonDelay)
			defer timer.Stop()
			select {
			case <-timer.C:
				c.dispatchScheduledInputCommand(chain, commands)
			case <-chain.cancel:
				return
			}
		}()
	case commandinput.WaitUnbusy:
		c.setInputChainStatus(chain, chain.total-len(commands)+1, "unbusy", "", 0, 0, 0)
		c.enqueueInputWaiter(chain, commands)
	default:
		c.dispatchScheduledInputCommand(chain, commands)
	}
}

func (c *Client) dispatchScheduledInputCommand(chain *inputChain, commands []commandinput.Command) {
	if err := c.dispatchInputCommand(chain, commands); err != nil {
		c.emit(types.ErrorEvent{Context: "PraetorScript", Err: err})
	}
}

func (c *Client) dispatchInputCommand(chain *inputChain, commands []commandinput.Command) error {
	if len(commands) == 0 {
		c.finishInputChain(chain)
		return nil
	}
	if !c.inputChainIsActive(chain) || c.session() != chain.sess {
		c.finishInputChain(chain)
		return nil
	}

	rawCurrent := commands[0]
	current, err := commandinput.ResolveLiveCommand(rawCurrent, c.liveValueSnapshot())
	if err != nil {
		c.finishInputChain(chain)
		return fmt.Errorf("resolving live PraetorScript value: %w", err)
	}
	remaining := commands[1:]
	switch current.Kind {
	case commandinput.KindWait:
		c.setInputChainStatus(chain, chain.total-len(commands)+1, "wait", "", current.Duration, 0, 0)
		c.scheduleInputWait(chain, current.Duration, remaining)
		return nil
	case commandinput.KindWaitFor:
		reaction := c.registerInputReaction(chain, current, "", true, remaining)
		if reaction == nil {
			c.finishInputChain(chain)
		} else {
			c.advanceInputOnLiveValues()
		}
		return nil
	case commandinput.KindNotify:
		c.setInputChainStatus(chain, chain.total-len(commands)+1, "notify", current.Title, 0, 0, 0)
		c.sendInputNotification(current.Title, current.Text)
		c.scheduleInputCommands(chain, remaining)
		return nil
	case commandinput.KindRepeat:
		reaction := c.registerInputReaction(chain, current, rawCurrent.Text, false, remaining)
		if reaction == nil {
			c.finishInputChain(chain)
			return nil
		}
		if err := c.sendCommand(chain.sess, current.Text); err != nil {
			c.removeInputReaction(reaction)
			c.finishInputChain(chain)
			return err
		}
		c.armInputReactionValues(reaction)
		c.advanceInputOnLiveValues()
		return nil
	case commandinput.KindSetVariable:
		c.setInputChainStatus(chain, chain.total-len(commands)+1, "set-var", current.Variable, 0, 0, 0)
		if err := c.setInputVariable(current.Variable, current.Value); err != nil {
			c.finishInputChain(chain)
			return fmt.Errorf("saving variable %q: %w", current.Variable, err)
		}
		c.scheduleInputCommands(chain, remaining)
		return nil
	case commandinput.KindAddVariable:
		c.setInputChainStatus(chain, chain.total-len(commands)+1, "add-var", current.Variable, 0, 0, 0)
		if err := c.addInputVariable(current.Variable, current.Amount); err != nil {
			c.finishInputChain(chain)
			return err
		}
		c.scheduleInputCommands(chain, remaining)
		return nil
	}

	// Register an && continuation before sending the command that can produce
	// its unbusy response. A following wait-for directive is likewise armed before
	// the send, then owns the rest of the chain; a fast server may reply before
	// Send returns.
	var waiter *inputContinuation
	var reaction *inputReaction
	if len(remaining) > 0 && remaining[0].Kind == commandinput.KindWaitFor {
		next, resolveErr := commandinput.ResolveLiveCommand(remaining[0], c.liveValueSnapshot())
		if resolveErr != nil {
			c.finishInputChain(chain)
			return fmt.Errorf("resolving live PraetorScript value: %w", resolveErr)
		}
		reaction = c.registerInputReaction(chain, next, "", false, remaining[1:])
	} else if len(remaining) > 0 && remaining[0].Wait == commandinput.WaitUnbusy {
		// The continuation is armed before this command is sent so a fast
		// response cannot be missed. Publish that pending step at the same time;
		// otherwise the chain remains visibly stuck at its initial 0/N
		// "starting" snapshot until the first unbusy response arrives.
		c.setInputChainStatus(chain, chain.total-len(remaining)+1, "unbusy", "", 0, 0, 0)
		waiter = c.enqueueInputWaiter(chain, remaining)
	}
	if reaction == nil && waiter == nil {
		c.setInputChainStatus(chain, chain.total-len(commands)+1, "send", current.Text, 0, 0, 0)
	}
	if err := c.sendCommand(chain.sess, current.Text); err != nil {
		if waiter != nil {
			c.removeInputWaiter(waiter)
		}
		if reaction != nil {
			c.removeInputReaction(reaction)
		}
		c.finishInputChain(chain)
		return err
	}
	if reaction != nil {
		c.armInputReactionValues(reaction)
		c.advanceInputOnLiveValues()
		return nil
	}
	if len(remaining) == 0 {
		c.finishInputChain(chain)
	} else if waiter == nil {
		c.scheduleInputCommands(chain, remaining)
	}
	return nil
}

func (c *Client) scheduleInputWait(chain *inputChain, duration time.Duration, commands []commandinput.Command) {
	go func() {
		timer := time.NewTimer(duration)
		defer timer.Stop()
		select {
		case <-timer.C:
			c.scheduleInputCommands(chain, commands)
		case <-chain.cancel:
		}
	}()
}

func (c *Client) registerInputReaction(chain *inputChain, command commandinput.Command, repeatTemplate string, valuesArmed bool, commands []commandinput.Command) *inputReaction {
	c.inputChainMu.Lock()
	if _, ok := c.inputChains[chain]; !ok || c.session() != chain.sess {
		c.inputChainMu.Unlock()
		return nil
	}
	reaction := &inputReaction{
		chain:           chain,
		commands:        commands,
		match:           command.Match,
		matchCondition:  command.MatchCondition,
		cancel:          command.Cancel,
		cancelCondition: command.CancelCondition,
		repeat:          command.Text,
		repeatTemplate:  repeatTemplate,
		valuesArmed:     valuesArmed,
		timeout:         command.Timeout,
		done:            make(chan struct{}),
		max:             command.Max,
		count:           command.Count,
	}
	step := chain.total - len(commands)
	if repeatTemplate != "" {
		reaction.attempts = 1
		attemptLimit := command.Max
		if command.Count > 0 {
			attemptLimit = command.Count
		}
		setInputChainStatusLocked(chain, step, "repeat", command.Text, command.Timeout, reaction.attempts, attemptLimit)
	} else {
		detail := command.Match
		if command.MatchCondition != nil {
			detail = formatValueCondition(command.MatchCondition)
		}
		setInputChainStatusLocked(chain, step, "wait-for", detail, command.Timeout, 0, 0)
	}
	c.inputReactions = append(c.inputReactions, reaction)
	if repeatTemplate != "" {
		// Register before sending so a fast unbusy response cannot be missed.
		c.inputWaiters = append(c.inputWaiters, &inputContinuation{chain: chain, reaction: reaction})
	}
	c.inputChainMu.Unlock()
	if command.Timeout > 0 {
		go c.expireInputReaction(reaction)
	}
	return reaction
}

func formatValueCondition(condition *commandinput.ValueCondition) string {
	if condition == nil {
		return ""
	}
	return "my." + condition.Field + " " + condition.Operator + " " + condition.Operand
}

func (c *Client) armInputReactionValues(reaction *inputReaction) {
	c.inputChainMu.Lock()
	defer c.inputChainMu.Unlock()
	if c.inputReactionIsActiveLocked(reaction) {
		reaction.valuesArmed = true
	}
}

func (c *Client) removeInputReaction(target *inputReaction) {
	c.inputChainMu.Lock()
	defer c.inputChainMu.Unlock()
	c.removeInputReactionLocked(target)
}

func (c *Client) removeInputReactionLocked(target *inputReaction) {
	reactions := c.inputReactions[:0]
	removed := false
	for _, reaction := range c.inputReactions {
		if reaction != target {
			reactions = append(reactions, reaction)
		} else {
			removed = true
		}
	}
	c.inputReactions = reactions
	waiters := c.inputWaiters[:0]
	for _, pending := range c.inputWaiters {
		if pending.reaction != target {
			waiters = append(waiters, pending)
		}
	}
	c.inputWaiters = waiters
	if removed {
		close(target.done)
	}
}

func (c *Client) expireInputReaction(reaction *inputReaction) {
	timer := time.NewTimer(reaction.timeout)
	defer timer.Stop()
	select {
	case <-timer.C:
		c.inputChainMu.Lock()
		if !c.inputReactionIsActiveLocked(reaction) {
			c.inputChainMu.Unlock()
			return
		}
		kind := "wait-for"
		detail := reaction.match
		if reaction.matchCondition != nil {
			detail = formatValueCondition(reaction.matchCondition)
		}
		if reaction.repeat != "" {
			kind = "repeat"
			detail = reaction.repeat
		}
		c.cancelInputChainLocked(reaction.chain)
		c.inputChainMu.Unlock()
		c.emit(types.ErrorEvent{Context: "PraetorScript", Err: fmt.Errorf("%s timed out while waiting for %q", kind, detail)})
	case <-reaction.done:
	case <-reaction.chain.cancel:
	}
}

func (c *Client) sendInputNotification(title, message string) {
	if c.desktopNotify != nil {
		go c.desktopNotify(title, message, c.notificationSound.Load())
	}
	c.sendDiscordScriptNotification(title, message)
	c.emit(types.NotificationEvent{Title: title, Message: message})
}

func (c *Client) sendDiscordScriptNotification(title, message string) {
	if c.discordNotify != nil {
		go func() {
			if err := c.discordNotify.Send(context.Background(), NotificationCategoryScript, title, message); err != nil {
				log.Printf("[NOTIFY] Discord delivery failed: %v", err)
			}
		}()
	}
}

func (c *Client) inputChainIsActive(chain *inputChain) bool {
	c.inputChainMu.Lock()
	defer c.inputChainMu.Unlock()
	_, ok := c.inputChains[chain]
	return ok
}

func (c *Client) enqueueInputWaiter(chain *inputChain, commands []commandinput.Command) *inputContinuation {
	c.inputChainMu.Lock()
	defer c.inputChainMu.Unlock()
	if _, ok := c.inputChains[chain]; !ok || c.session() != chain.sess {
		return nil
	}
	pending := &inputContinuation{chain: chain, commands: commands}
	c.inputWaiters = append(c.inputWaiters, pending)
	return pending
}

func (c *Client) removeInputWaiter(target *inputContinuation) {
	c.inputChainMu.Lock()
	defer c.inputChainMu.Unlock()
	for i, pending := range c.inputWaiters {
		if pending == target {
			c.inputWaiters = append(c.inputWaiters[:i], c.inputWaiters[i+1:]...)
			return
		}
	}
}

func (c *Client) finishInputChain(chain *inputChain) {
	c.inputChainMu.Lock()
	defer c.inputChainMu.Unlock()
	delete(c.inputChains, chain)
	kept := c.inputWaiters[:0]
	for _, pending := range c.inputWaiters {
		if pending.chain != chain {
			kept = append(kept, pending)
		}
	}
	c.inputWaiters = kept
	reactions := c.inputReactions[:0]
	for _, reaction := range c.inputReactions {
		if reaction.chain != chain {
			reactions = append(reactions, reaction)
		} else {
			close(reaction.done)
		}
	}
	c.inputReactions = reactions
}

// InputChainActive reports whether any typed input still has queued commands,
// a timer, a substring reaction, or a repeat waiting for an unbusy response.
func (c *Client) InputChainActive() bool {
	c.inputChainMu.Lock()
	defer c.inputChainMu.Unlock()
	return len(c.inputChains) > 0
}

// InputChainStatus returns a live snapshot for the oldest active chain. It is
// intentionally read-only and cheap enough for the GUI's half-second poll.
func (c *Client) InputChainStatus() InputChainStatus {
	c.inputChainMu.Lock()
	defer c.inputChainMu.Unlock()
	status := InputChainStatus{Active: len(c.inputChains) > 0, Chains: len(c.inputChains)}
	if !status.Active {
		return status
	}
	var oldest *inputChain
	for chain := range c.inputChains {
		if oldest == nil || chain.id < oldest.id {
			oldest = chain
		}
	}
	status.Step = oldest.step
	status.Total = oldest.total
	status.State = oldest.state
	status.Detail = oldest.detail
	status.DurationMS = oldest.duration.Milliseconds()
	status.Attempts = oldest.attempts
	status.MaxAttempts = oldest.maxAttempts
	if !oldest.deadline.IsZero() {
		status.RemainingMS = time.Until(oldest.deadline).Milliseconds()
		if status.RemainingMS < 0 {
			status.RemainingMS = 0
		}
	}
	return status
}

func (c *Client) setInputChainStatus(chain *inputChain, step int, state, detail string, duration time.Duration, attempts, max int) {
	c.inputChainMu.Lock()
	defer c.inputChainMu.Unlock()
	if _, ok := c.inputChains[chain]; !ok {
		return
	}
	setInputChainStatusLocked(chain, step, state, detail, duration, attempts, max)
}

func setInputChainStatusLocked(chain *inputChain, step int, state, detail string, duration time.Duration, attempts, max int) {
	chain.step = step
	chain.state = state
	chain.detail = detail
	chain.duration = duration
	chain.attempts = attempts
	chain.maxAttempts = max
	chain.deadline = time.Time{}
	if duration > 0 {
		chain.deadline = time.Now().Add(duration)
	}
}

// AbortInputChains immediately discards every queued typed-input continuation.
// It returns the number of chains canceled. Commands already sent are not
// recalled, but all timers, reactions, repeats, and && waiters are removed.
func (c *Client) AbortInputChains() int {
	c.inputChainMu.Lock()
	defer c.inputChainMu.Unlock()
	count := len(c.inputChains)
	for chain := range c.inputChains {
		close(chain.cancel)
		delete(c.inputChains, chain)
	}
	for _, reaction := range c.inputReactions {
		close(reaction.done)
	}
	c.inputWaiters = nil
	c.inputReactions = nil
	return count
}

func isInputUnbusy(text string) bool {
	for _, message := range inputUnbusyMessages {
		if strings.Contains(text, message) {
			return true
		}
	}
	return false
}

// advanceInputOnText first resolves substring reactions, then lets an unbusy
// line release exactly one FIFO waiter. A repeat occupies that same FIFO as an
// && continuation, so one server response can never retry multiple commands.
func (c *Client) advanceInputOnText(text string) {
	c.inputChainMu.Lock()
	sess := c.session()
	var completed []*inputReaction
	for i := 0; i < len(c.inputReactions); {
		reaction := c.inputReactions[i]
		if reaction.chain.sess != sess {
			i++
			continue
		}
		if reaction.cancel != "" && strings.Contains(text, reaction.cancel) {
			c.cancelInputChainLocked(reaction.chain)
			continue
		}
		if reaction.match != "" && strings.Contains(text, reaction.match) {
			c.removeInputReactionLocked(reaction)
			completed = append(completed, reaction)
			continue
		}
		i++
	}

	var pending *inputContinuation
	if isInputUnbusy(text) {
		for len(c.inputWaiters) > 0 {
			candidate := c.inputWaiters[0]
			c.inputWaiters = c.inputWaiters[1:]
			if candidate.chain.sess == sess {
				if _, ok := c.inputChains[candidate.chain]; !ok {
					continue
				}
				if candidate.reaction != nil && !c.inputReactionIsActiveLocked(candidate.reaction) {
					continue
				}
				pending = candidate
				break
			}
		}
	}
	c.inputChainMu.Unlock()

	for _, reaction := range completed {
		c.scheduleInputCommands(reaction.chain, reaction.commands)
	}
	if pending != nil {
		if pending.reaction != nil {
			c.scheduleRepeatAfterUnbusy(pending.reaction)
		} else {
			c.scheduleInputAfterUnbusy(pending)
		}
	}
}

func (c *Client) advanceInputOnLiveValues() {
	values := c.liveValueSnapshot()
	c.inputChainMu.Lock()
	sess := c.session()
	var completed []*inputReaction
	var evaluationErrors []error
	for i := 0; i < len(c.inputReactions); {
		reaction := c.inputReactions[i]
		if reaction.chain.sess != sess || !reaction.valuesArmed {
			i++
			continue
		}
		cancelled, err := commandinput.EvaluateValueCondition(reaction.cancelCondition, values)
		if err != nil {
			c.cancelInputChainLocked(reaction.chain)
			evaluationErrors = append(evaluationErrors, err)
			continue
		}
		if cancelled {
			c.cancelInputChainLocked(reaction.chain)
			continue
		}
		matched, err := commandinput.EvaluateValueCondition(reaction.matchCondition, values)
		if err != nil {
			c.cancelInputChainLocked(reaction.chain)
			evaluationErrors = append(evaluationErrors, err)
			continue
		}
		if matched {
			c.removeInputReactionLocked(reaction)
			completed = append(completed, reaction)
			continue
		}
		i++
	}
	c.inputChainMu.Unlock()

	for _, err := range evaluationErrors {
		c.emit(types.ErrorEvent{Context: "PraetorScript", Err: fmt.Errorf("evaluating live condition: %w", err)})
	}
	for _, reaction := range completed {
		c.scheduleInputCommands(reaction.chain, reaction.commands)
	}
}

func (c *Client) inputReactionIsActiveLocked(target *inputReaction) bool {
	for _, reaction := range c.inputReactions {
		if reaction == target {
			return true
		}
	}
	return false
}

func (c *Client) scheduleRepeatAfterUnbusy(reaction *inputReaction) {
	if reaction.chain.unbusyDelay <= 0 {
		c.retryInputReaction(reaction)
		return
	}
	go func() {
		timer := time.NewTimer(reaction.chain.unbusyDelay)
		defer timer.Stop()
		select {
		case <-timer.C:
			c.retryInputReaction(reaction)
		case <-reaction.chain.cancel:
		}
	}()
}

func (c *Client) retryInputReaction(reaction *inputReaction) {
	repeat, resolveErr := commandinput.ExpandLiveValues(reaction.repeatTemplate, c.liveValueSnapshot())
	c.inputChainMu.Lock()
	if _, ok := c.inputChains[reaction.chain]; !ok || c.session() != reaction.chain.sess ||
		!c.inputReactionIsActiveLocked(reaction) {
		c.inputChainMu.Unlock()
		return
	}
	if resolveErr != nil {
		c.cancelInputChainLocked(reaction.chain)
		c.inputChainMu.Unlock()
		c.emit(types.ErrorEvent{Context: "PraetorScript", Err: fmt.Errorf("resolving live repeat command: %w", resolveErr)})
		return
	}
	if reaction.count > 0 && reaction.attempts >= reaction.count {
		commands := reaction.commands
		chain := reaction.chain
		c.removeInputReactionLocked(reaction)
		c.inputChainMu.Unlock()
		c.scheduleInputCommands(chain, commands)
		return
	}
	if reaction.max > 0 && reaction.attempts >= reaction.max {
		attempts := reaction.attempts
		command := reaction.repeat
		c.cancelInputChainLocked(reaction.chain)
		c.inputChainMu.Unlock()
		c.emit(types.ErrorEvent{Context: "PraetorScript", Err: fmt.Errorf("repeat reached its maximum of %d attempts for %q", attempts, command)})
		return
	}
	reaction.attempts++
	reaction.repeat = repeat
	attemptLimit := reaction.max
	if reaction.count > 0 {
		attemptLimit = reaction.count
	}
	setInputChainStatusLocked(reaction.chain, reaction.chain.step, "repeat", repeat, 0, reaction.attempts, attemptLimit)
	// Re-arm before sending for the same fast-response reason as the first try.
	c.inputWaiters = append(c.inputWaiters, &inputContinuation{chain: reaction.chain, reaction: reaction})
	c.inputChainMu.Unlock()

	if err := c.sendCommand(reaction.chain.sess, repeat); err != nil {
		c.removeInputReaction(reaction)
		c.finishInputChain(reaction.chain)
	}
}

func (c *Client) cancelInputChainLocked(chain *inputChain) {
	if _, ok := c.inputChains[chain]; !ok {
		return
	}
	close(chain.cancel)
	delete(c.inputChains, chain)
	waiters := c.inputWaiters[:0]
	for _, pending := range c.inputWaiters {
		if pending.chain != chain {
			waiters = append(waiters, pending)
		}
	}
	c.inputWaiters = waiters
	reactions := c.inputReactions[:0]
	for _, reaction := range c.inputReactions {
		if reaction.chain != chain {
			reactions = append(reactions, reaction)
		} else {
			close(reaction.done)
		}
	}
	c.inputReactions = reactions
}

func (c *Client) scheduleInputAfterUnbusy(pending *inputContinuation) {
	if pending.chain.unbusyDelay <= 0 {
		c.dispatchScheduledInputCommand(pending.chain, pending.commands)
		return
	}
	go func() {
		timer := time.NewTimer(pending.chain.unbusyDelay)
		defer timer.Stop()
		select {
		case <-timer.C:
			c.dispatchScheduledInputCommand(pending.chain, pending.commands)
		case <-pending.chain.cancel:
			return
		}
	}()
}

func (c *Client) clearInputChains(sess *session.Session) {
	c.inputChainMu.Lock()
	for chain := range c.inputChains {
		if chain.sess == sess {
			close(chain.cancel)
			delete(c.inputChains, chain)
		}
	}
	kept := c.inputWaiters[:0]
	for _, pending := range c.inputWaiters {
		if pending.chain.sess != sess {
			kept = append(kept, pending)
		}
	}
	c.inputWaiters = kept
	reactions := c.inputReactions[:0]
	for _, reaction := range c.inputReactions {
		if reaction.chain.sess != sess {
			reactions = append(reactions, reaction)
		} else {
			close(reaction.done)
		}
	}
	c.inputReactions = reactions
	c.inputChainMu.Unlock()
}

// emit delivers an event to the events channel. Guaranteed events block until
// delivered: lifecycle events (connect, disconnect, mode change) because a
// dropped DisconnectedEvent leaves the UI rendering a live-looking session, and
// game text because it is unique and unrecoverable — dropping it truncates a
// large server message mid-block and loses the line from the session log too.
// Blocking here propagates backpressure through the line channel to TCP, which
// is the correct response to a UI that cannot keep up.
//
// Status and SKOOT bar events stay droppable: those are coalescible snapshots
// where the newest supersedes the old, so a dropped one costs nothing. A
// GameCommandSentEvent is guaranteed because character-profile detection uses
// it to follow play/sleep commands after PraetorScript expansion and dispatch.
func (c *Client) emit(ev types.Event) {
	switch ev.(type) {
	case types.ConnectedEvent, types.DisconnectedEvent, types.ModeChangeEvent,
		types.GameTextEvent, types.SuppressedGameTextEvent, types.GameCommandSentEvent:
		c.events <- ev
	default:
		select {
		case c.events <- ev:
		default:
			log.Printf("[CLIENT] event channel full, dropping event %T", ev)
		}
	}
}

// emitOrStop is emit for callers that must stay cancellable while blocked. A
// guaranteed event (game text echo) would otherwise pin drainLoop inside a
// channel send where it can no longer observe stop, hanging Run's wg.Wait() at
// teardown if the consumer has stopped draining.
func (c *Client) emitOrStop(ev types.Event, stop <-chan struct{}) {
	select {
	case c.events <- ev:
	case <-stop:
	}
}

// processLine classifies a raw protocol line and routes it to the appropriate
// handler.
func (c *Client) processLine(line string) {
	msgType := protocol.ClassifyLine(line)

	// Log every raw line with its classification.
	switch msgType {
	case protocol.MsgSkoot:
		log.Printf("[RECV:SKOOT] %s", line)
	case protocol.MsgMapURL:
		log.Printf("[RECV:MAPURL] %s", line)
	case protocol.MsgSecret:
		log.Printf("[RECV:SECRET] (redacted)")
	case protocol.MsgGameText:
		log.Printf("[RECV:TEXT] %s", line)
	}

	switch msgType {
	case protocol.MsgSkoot:
		c.handleSkoot(line)
	case protocol.MsgMapURL:
		url := protocol.ParseMapURL(line)
		c.emit(types.MapURLEvent{URL: url})
	case protocol.MsgSecret:
		// Only the pre-handshake SECRET line is the auth token; after the
		// handshake, game text starting "SECRET " must not be swallowed or
		// trigger a garbage auth re-send.
		if c.handshakeDone {
			c.handleGameText(line)
		} else {
			c.handleSecret(line)
		}
	case protocol.MsgGameText:
		c.handleGameText(line)
	}
}

// handleSkoot parses SKOOT protocol lines and emits status updates.
func (c *Client) handleSkoot(line string) {
	seq, payload, err := protocol.ParseSkoot(line)
	if err != nil {
		log.Printf("[CLIENT] skoot parse error: %v", err)
		return
	}

	ev := protocol.InterpretSkoot(seq, payload)
	if ev == nil {
		// Unhandled SKOOT channel — log for discovery.
		log.Printf("[CLIENT] unhandled SKOOT ch=%d: %s", seq, payload)
		return
	}

	ev.Channel = seq
	ev.RawPayload = payload
	c.emit(*ev)

	// Open help URLs in the system browser, but only after validating the scheme:
	// the URL is server-supplied, so a hostile/compromised (or MITM'd cleartext)
	// server could otherwise auto-launch file:// or custom-scheme URLs.
	if ev.HelpURL != "" {
		c.openHelpURL(ev.HelpURL)
	}

	// Update engine status values for Lua access.
	c.Engine.Status().Update(ev.Health, ev.Fatigue, ev.Encumbrance, ev.Satiation)
	if c.updateLiveValues(ev) {
		c.advanceInputOnLiveValues()
	}
}

// handleSecret processes SECRET lines by performing the auth handshake.
// Uses the passCookie from the HTTP login (not the raw password).
func (c *Client) handleSecret(line string) {
	secret := protocol.ParseSecret(line)

	if c.authUser == "" || c.authPassCookie == "" {
		log.Printf("[CLIENT] no auth credentials available for SKOOT handshake")
		return
	}

	msgs := session.BuildAuthMessages(c.authUser, c.authPassCookie, secret)
	sess := c.session()
	for _, msg := range msgs {
		if err := sess.Send(msg); err != nil {
			log.Printf("[CLIENT] auth send error: %v", err)
			return
		}
	}
	// Handshake complete for this connection: later "SECRET " lines are game text.
	c.handshakeDone = true
}

// handleGameText parses HTML, classifies text, emits the event, then runs it
// through the engine and drains the command queue.
func (c *Client) handleGameText(line string) {
	// Filter out any lines that are actually SKOOT/MAPURL data that slipped
	// through classification (e.g., embedded in multi-line content).
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "SKOOT ") || strings.HasPrefix(trimmed, "MAPURL ") {
		log.Printf("[CLIENT] filtered misclassified protocol line: %s", trimmed)
		return
	}

	result := protocol.ParseHTMLWithIndent(line, c.htmlIndent)
	c.htmlIndent = result.IndentLevel

	// Filter protocol lines that arrived wrapped in HTML — ClassifyLine
	// missed them because the raw line started with a tag, not "SKOOT ".
	stripped := strings.TrimSpace(result.Text)
	if strings.HasPrefix(stripped, "SKOOT ") || strings.HasPrefix(stripped, "MAPURL ") {
		// Routine protocol recovery belongs with wire-level receive tracing. The
		// [RECV:] prefix routes it to DEBUG instead of filling normal INFO logs.
		log.Printf("[RECV:PROTOCOL-WRAPPED] %s", stripped)
		if strings.HasPrefix(stripped, "SKOOT ") {
			c.handleSkoot(stripped)
		}
		return
	}

	// Lines from ignored OOC accounts / Think characters are emitted as
	// SuppressedGameTextEvent (placeholder + original) instead of
	// GameTextEvent. The session log, desktop notify, and engine all key
	// off GameTextEvent, so the early return suppresses them as required.
	if ch, name, hit := c.ignore.Match(result.Text); hit {
		c.emitSuppressed(result, ch, name)
		return
	}

	// Emit a blank line before section breaks (</pre> boundaries).
	if result.SectionBreak {
		c.emit(types.GameTextEvent{
			Timestamp: time.Now(),
		})
	}

	c.emit(types.GameTextEvent{
		Text:      result.Text,
		Styled:    result.Segments,
		Timestamp: time.Now(),
		Raw:       line,
	})

	// Emit a blank line after horizontal rules for visual separation.
	if result.HasHR {
		c.emit(types.GameTextEvent{
			Timestamp: time.Now(),
		})
	}

	if result.Text != "" {
		c.Engine.Process(result.Text)
		c.emitStatusUpdateIfChanged()
		c.advanceInputOnText(result.Text)
	}
}

// emitSuppressed builds a SuppressedGameTextEvent for the given parse
// result and channel/name capture, then emits it. Engine processing
// and the regular GameTextEvent are skipped by the caller.
func (c *Client) emitSuppressed(result protocol.HTMLResult, ch IgnoreChannel, name string) {
	placeholderText := fmt.Sprintf("[suppressed: %s %s]", name, ch.String())
	placeholderStyled := []types.StyledSegment{
		{
			Text:   placeholderText,
			Color:  "#888888",
			Italic: true,
		},
	}
	c.emit(types.SuppressedGameTextEvent{
		Channel:           types.IgnoreChannel(ch),
		SourceName:        name,
		PlaceholderText:   placeholderText,
		PlaceholderStyled: placeholderStyled,
		OriginalText:      result.Text,
		OriginalStyled:    result.Segments,
		Timestamp:         time.Now(),
	})
}

// emitStatusUpdateIfChanged avoids rebuilding the full state/metrics history on
// lines that did not mutate either store.
func (c *Client) emitStatusUpdateIfChanged() {
	stateRevision := c.Engine.State().Revision()
	metricsRevision := c.Engine.Metrics().Revision()
	c.statusMu.Lock()
	if stateRevision == c.statusStateRevision && metricsRevision == c.statusMetricsRevision {
		c.statusMu.Unlock()
		return
	}
	c.statusStateRevision = stateRevision
	c.statusMetricsRevision = metricsRevision
	c.statusMu.Unlock()
	c.emitStatusUpdate()
}

// emitStatusUpdate sends a StatusUpdateEvent with current mode, display state,
// and metrics. Callers that know the mode changed use this forced form.
func (c *Client) emitStatusUpdate() {
	c.statusMu.Lock()
	c.statusStateRevision = c.Engine.State().Revision()
	c.statusMetricsRevision = c.Engine.Metrics().Revision()
	c.statusMu.Unlock()
	displayVals := c.Engine.State().DisplayValues()
	var items []types.StateDisplayItem
	for _, dv := range displayVals {
		items = append(items, types.StateDisplayItem{Label: dv.Label, Value: dv.Value})
	}

	ev := types.StatusUpdateEvent{
		Mode:         c.Engine.CurrentMode(),
		DisplayState: items,
	}

	// Snapshot current metrics session.
	if cur := c.Engine.Metrics().Current(); cur != nil {
		snap := &types.MetricSnapshot{
			Mode:  cur.Mode,
			Start: cur.StartTime,
			End:   cur.EndTime,
		}
		for _, e := range cur.Entries {
			snap.Entries = append(snap.Entries, types.MetricSnapshotEntry{
				Label: e.Label,
				Value: e.Value,
			})
		}
		ev.MetricsCurrent = snap
	}

	// Snapshot history.
	for _, h := range c.Engine.Metrics().History() {
		snap := types.MetricSnapshot{
			Mode:  h.Mode,
			Start: h.StartTime,
			End:   h.EndTime,
		}
		for _, e := range h.Entries {
			snap.Entries = append(snap.Entries, types.MetricSnapshotEntry{
				Label: e.Label,
				Value: e.Value,
			})
		}
		ev.MetricsHistory = append(ev.MetricsHistory, snap)
	}

	c.emit(ev)
}

// drainLoop is the single command sender for one connection. It is the only
// goroutine that pops the queue and calls Send, which makes min-interval pacing
// a race-free local time.Since and keeps sends in FIFO order across differing
// per-command delays. It parks on the queue's Notify signal when idle (so a
// timer-enqueued command still goes out on a quiet connection) and exits when
// stop closes. sess is captured for this connection's lifetime, so a reconnect
// that reassigns c.Session never redirects an in-flight command.
func (c *Client) drainLoop(sess *session.Session, stop <-chan struct{}) {
	queue := c.Engine.Queue()
	var lastSend time.Time
	// Temporary sampled diagnostics; join the reporter before leaving so the
	// final snapshot includes cancellation or failure of an in-flight command.
	telemetryStop := make(chan struct{})
	telemetryDone := make(chan struct{})
	go func() {
		defer close(telemetryDone)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				queue.LogTelemetry()
			case <-telemetryStop:
				queue.LogTelemetry()
				return
			}
		}
	}()
	defer func() { close(telemetryStop); <-telemetryDone }()

	for {
		cmd, gen, ok := queue.DequeueGen()
		if !ok {
			// Queue empty: park until something is enqueued or we're stopped.
			select {
			case <-queue.Notify():
				continue
			case <-stop:
				return
			}
		}

		backlog := time.Since(cmd.QueuedAt)
		var pacingDelay, intervalWait time.Duration
		record := func(outcome string, sendTime time.Duration) {
			queue.RecordDelivery(cmd, outcome, backlog, pacingDelay, intervalWait, sendTime)
		}
		// Respect the command's own delay, interruptibly.
		if cmd.Delay > 0 {
			started := time.Now()
			select {
			case <-time.After(cmd.Delay):
				pacingDelay = time.Since(started)
			case <-stop:
				pacingDelay = time.Since(started)
				record("cancelled", 0)
				return
			}
		}

		// Enforce the minimum interval since the last send. The first send (zero
		// lastSend) goes immediately.
		if !lastSend.IsZero() {
			if gap, floor := time.Since(lastSend), queue.MinInterval(); gap < floor {
				started := time.Now()
				select {
				case <-time.After(floor - gap):
					intervalWait = time.Since(started)
				case <-stop:
					intervalWait = time.Since(started)
					record("cancelled", 0)
					return
				}
			}
		}

		// If a mode switch cleared the queue while we were sleeping, this command
		// belongs to a retired generation — drop it instead of sending stale
		// old-mode output onto the wire.
		if queue.Generation() != gen {
			record("cancelled", 0)
			continue
		}

		sendStarted := time.Now()
		if err := sess.Send(cmd.Command); err != nil {
			record("failed", time.Since(sendStarted))
			log.Printf("[CLIENT] queue send error: %v", err)
			// A WebSocket write error is terminal. Close the session so the
			// involuntary-disconnect flow runs promptly instead of waiting out
			// the read deadline, and stop draining this dead connection.
			sess.Close()
			return
		}
		lastSend = time.Now()
		record("sent", lastSend.Sub(sendStarted))

		// Echo engine commands in the output if script echo is enabled.
		if c.EchoScript() {
			c.emitOrStop(types.GameTextEvent{
				Styled: []types.StyledSegment{{
					Text:   cmd.Command,
					Italic: true,
				}},
				Timestamp: time.Now(),
				IsEcho:    true,
			}, stop)
		}
	}
}

// sendNotification handles Lua notify() calls. Script notifications are
// opt-in and, when disabled, produce neither an OS notification nor a GUI toast.
func (c *Client) sendNotification(title, message string) {
	if !c.allowScriptNotifications.Load() {
		return
	}
	if c.desktopNotify != nil {
		go c.desktopNotify(title, message, c.notificationSound.Load())
	}
	c.sendDiscordScriptNotification(title, message)
	c.emit(types.NotificationEvent{Title: title, Message: message})
}

// handleLocalCommand parses and executes slash commands.
func (c *Client) handleLocalCommand(input string) error {
	parts, err := commandinput.SplitWords(input)
	if err != nil {
		log.Printf("[CLIENT] invalid command arguments: %v", err)
		return err
	}
	if len(parts) == 0 {
		return nil
	}

	cmd := strings.ToLower(parts[0])

	switch cmd {
	case "/mode", "/sm":
		// /mode <name> [args...] (alias: /sm)
		if len(parts) < 2 {
			log.Printf("[CLIENT] /mode requires a mode name")
			return nil
		}
		mode := parts[1]
		if strings.EqualFold(mode, "disable") {
			mode = "disable"
		}
		var args []string
		if len(parts) > 2 {
			args = parts[2:]
		}
		c.Engine.SetMode(mode, args)

	case "/toggle":
		if len(parts) < 2 {
			log.Printf("[CLIENT] /toggle requires a label")
			return nil
		}
		label := parts[1]
		key, ok := c.Engine.State().ResolveLabel(label)
		if !ok {
			log.Printf("[CLIENT] unknown state label: %s", label)
			return nil
		}
		c.Engine.State().Toggle(key)
		c.emitStatusUpdate()

	case "/set":
		if len(parts) < 3 {
			log.Printf("[CLIENT] /set requires a label and value")
			return nil
		}
		label := parts[1]
		value := strings.Join(parts[2:], " ")
		key, ok := c.Engine.State().ResolveLabel(label)
		if !ok {
			log.Printf("[CLIENT] unknown state label: %s", label)
			return nil
		}
		c.Engine.State().SetFromString(key, value)
		c.emitStatusUpdate()

	case "/set-variable", "/set-var":
		if len(parts) < 3 {
			return fmt.Errorf("/set-variable requires a name and value")
		}
		name := parts[1]
		if !config.ValidVariableName(name) {
			return fmt.Errorf("invalid variable name %q", name)
		}
		value := strings.Join(parts[2:], " ")
		if err := c.setInputVariable(name, value); err != nil {
			return fmt.Errorf("saving variable %q: %w", name, err)
		}

	case "/wiki":
		// Strip "/wiki " prefix; trim spaces.
		rest := strings.TrimSpace(strings.TrimPrefix(input, parts[0]))
		if rest == "" {
			// Bare /wiki — ask the TUI to open the bookmark menu.
			c.emit(types.WikiOpenMenuEvent{})
			return nil
		}
		slug, ok := wiki.Lookup(rest)
		if !ok {
			c.emit(types.GameTextEvent{
				Styled: []types.StyledSegment{{
					Text:   fmt.Sprintf("unknown wiki bookmark %q (type /wiki for the list)", rest),
					Color:  "#e8a838",
					Italic: true,
				}},
				Timestamp: time.Now(),
				IsEcho:    true,
			})
			return nil
		}
		url := wiki.URL(slug)
		c.openURL(url)
		c.emit(types.GameTextEvent{
			Styled: []types.StyledSegment{{
				Text:   "opening wiki: " + url,
				Color:  "#e8a838",
				Italic: true,
			}},
			Timestamp: time.Now(),
			IsEcho:    true,
		})

	case "/maps", "/map":
		rest := strings.TrimSpace(strings.TrimPrefix(input, parts[0]))
		if rest == "" {
			c.emit(types.MapsOpenMenuEvent{})
			return nil
		}
		slug, ok := wiki.LookupMap(rest)
		if !ok {
			// Suggest close matches via Levenshtein.
			suggestions := suggestMaps(rest, 3)
			if len(suggestions) > 0 {
				c.emit(types.GameTextEvent{
					Styled: []types.StyledSegment{{
						Text:   fmt.Sprintf("unknown map %q. did you mean: %s? (or /maps for the list)", rest, strings.Join(suggestions, ", ")),
						Color:  "#e8a838",
						Italic: true,
					}},
					Timestamp: time.Now(),
					IsEcho:    true,
				})
			} else {
				c.emit(types.GameTextEvent{
					Styled: []types.StyledSegment{{
						Text:   fmt.Sprintf("unknown map %q (type /maps for the list)", rest),
						Color:  "#e8a838",
						Italic: true,
					}},
					Timestamp: time.Now(),
					IsEcho:    true,
				})
			}
			return nil
		}
		url := wiki.URL(slug)
		c.openURL(url)
		c.emit(types.GameTextEvent{
			Styled: []types.StyledSegment{{
				Text:   "opening map: " + url,
				Color:  "#e8a838",
				Italic: true,
			}},
			Timestamp: time.Now(),
			IsEcho:    true,
		})

	case "/calc", "/rb":
		c.emit(types.CalcOpenMenuEvent{})

	default:
		log.Printf("[CLIENT] unknown command: %s", cmd)
		c.emit(types.GameTextEvent{
			Styled: []types.StyledSegment{{
				Text:   fmt.Sprintf("unknown command %q (type /help for commands)", cmd),
				Color:  "#e8a838",
				Italic: true,
			}},
			Timestamp: time.Now(),
			IsEcho:    true,
		})
	}
	return nil
}

// suggestMaps returns up to 3 known map keys whose Levenshtein distance
// from the input is small, sorted by ascending distance.
func suggestMaps(input string, maxDist int) []string {
	type cand struct {
		key  string
		dist int
	}
	var cands []cand
	lower := strings.ToLower(input)
	for _, k := range wiki.MapKeys() {
		d := textutil.Levenshtein(lower, strings.ToLower(k))
		if d <= maxDist {
			cands = append(cands, cand{k, d})
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].dist < cands[j].dist })
	if len(cands) > 3 {
		cands = cands[:3]
	}
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.key
	}
	return out
}

// isSafeExternalURL reports whether a URL is safe to hand to the system opener:
// it must parse cleanly, use the http or https scheme, and name a host. This
// fails closed on file://, javascript:, ssh://, scheme-relative, and empty URLs.
func isSafeExternalURL(raw string) bool {
	u, err := neturl.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.Host != ""
}

// openHelpURL opens a server-supplied help URL if it passes scheme validation;
// otherwise it logs the refusal and surfaces the URL as output text so the user
// can copy it deliberately instead of it being auto-launched.
func (c *Client) openHelpURL(raw string) {
	if !isSafeExternalURL(raw) {
		log.Printf("[CLIENT] refused to open non-http(s) help URL: %s", raw)
		c.emit(types.GameTextEvent{
			Styled: []types.StyledSegment{{
				Text:   "help link (not opened): " + raw,
				Color:  "#e8a838",
				Italic: true,
			}},
			Timestamp: time.Now(),
			IsEcho:    true,
		})
		return
	}
	c.openURL(raw)
}

// OpenBrowser opens a URL in the system's default browser.
func OpenBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		log.Printf("[CLIENT] cannot open browser on %s: %s", runtime.GOOS, url)
		return
	}
	if err := cmd.Start(); err != nil {
		log.Printf("[CLIENT] failed to open browser: %v", err)
		return
	}
	go cmd.Wait() // reap child process
}
