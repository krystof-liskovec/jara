package jara

import (
	"encoding/json"
	"io"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

// chatUI is one interface session. Its state is grouped by lifetime so each
// group can be reset as a whole: the turn state ends with each turn and the
// conversation state ends when another conversation opens.
type chatUI struct {
	c                 *appConnection
	out               io.Writer
	cwd, thread       string
	threadReady       bool
	connected         bool
	pending           map[string]chatPending
	pendingTurnModels map[string]chatTurnRequest
	items             map[string]json.RawMessage // items of the running turn, by ID
	// background carries work finished off the loop back onto it.
	background chan func()
	// latency is /status's measurement while it runs; lastLatency the one
	// it prints.
	latency, lastLatency *chatLatency
	// windowLinkLatency measures this device's link to the control plane;
	// nil where the window has none of its own.
	windowLinkLatency func() (time.Duration, error)

	chatSessionOptions
	chatTurnState
	chatConversationState
	chatModelState
	chatComposerState
	chatBrowserState
	chatExtras
	chatAgentTools
	chatReconnectState
	chatAgentState
}

// chatSessionOptions describe how this interface was started.
type chatSessionOptions struct {
	startedAt           time.Time
	workspaceLabel      string
	machine             string // where the session runs
	persistentSession   bool
	sharedTurnSelection bool            // the session applies model and effort to queued and manually sent turns
	pendingLine         string          // a command a menu choice runs, such as /remote NAME
	actionMenu          *chatActionMenu // the open menu of a command's actions
	copyBlocks          []string        // the code blocks /copy code offers
	resumeAtStart       bool
	resumeLatest        bool
	manualApprovals     bool // auto mode is the default
}

// chatTurnState lives while a turn runs.
type chatTurnState struct {
	turn                  string
	busy, cancel          bool
	turnStartedAt         time.Time
	attachedTurnActive    bool
	activityLabel         string
	activitySummaryItemID string
	activitySummaryIndex  int
	activitySummaryText   string
	approvals             []appMessage
	approvalDeadline      time.Time // auto mode approves approvals[0] then
	approvalShownAt       time.Time // when approvals[0] reached the front
	questionRequests      []chatQuestionRequest
	statusHidden          chatStatusHidden // bottom bar items turned off with /statusline
}

// chatConversationState belongs to the open conversation and is reset when
// another one opens.
type chatConversationState struct {
	planMode                 bool
	goal                     *protocol.ThreadGoal
	nextModel                string
	nextModelLabel           string
	nextReasoning            string
	pendingReasoningStep     int               // steps requested while the model catalog loads
	lastPrompt               string            // most recent prompt this window sent
	ownTurns                 map[string]string // turns this window started, by ID, with their prompt
	fallbackRetried          bool              // lastPrompt was already retried on the fallback
	promptLog                []chatPromptEntry
	contextUsage             chatContextUsage
	reasoningSummaryStreamed map[string]bool
	reasoningSummaryIndexes  map[string]int
	subagentPaths            map[string]string
	subagentItemDisplays     map[string]string
	chatAgentsState          // subagents, and which one is shown
}

// chatModelState tracks the models in use and the catalog.
type chatModelState struct {
	defaults                     *protocol.DefaultModels // host defaults; nil while loading
	models                       *chatModelBrowser
	effectiveModel               string
	effectiveReasoning           string
	resolvedModel                string // concrete model behind a Claude alias
	modelSelectionGeneration     uint64
	reasoningSelectionGeneration uint64
}

// chatComposerState covers drafts and queued prompts.
type chatComposerState struct {
	composing           bool
	draft               []string
	draftBytes          int
	queuedPrompts       []chatQueuedPrompt
	queuePromptSequence uint64
	queueEditRequest    uint64
	prefill             string              // text to put back in the input box
	vimCommand          func(string) string // provided by the full-screen editor
	vimOn               func() bool         // whether it edits with Vim keys
	prefs               chatPrefs           // the device's saved preferences
	prefsChanged        bool                // a setting changed them, to save and apply
}

// chatBrowserState covers the pickers and the changes pane.
type chatBrowserState struct {
	pickerRequested        string
	modelRefresh           *chatModelBrowser // the list a refresh is loading
	sessions               *chatSessionBrowser
	sessionPickerRequested bool
	diff                   chatDiffState
	infoPanel              bool              // the /status panel is open: reports go to it
	infoReports            map[string]string // its reports that took a round trip, by tab
	scheduled              []chatSchedule    // what the /schedule menu lists
}

// chatExtras holds the conveniences around the conversation.
type chatExtras struct {
	afterHistory   string                   // note shown once the transcript reloads
	welcomeNote    string                   // afterHistory kept on the welcome screen of an empty conversation
	alert          func(string)             // writes an alert to the terminal; nil when not interactive
	alertsOff      bool                     // /alerts off
	mentions       chatMentionSearch        // @file completion
	images         map[int]string           // [Image #N] placeholders → data URLs
	customCommands []protocol.CustomCommand // prompt files usable as slash commands
	project        chatProjectStatus
}
