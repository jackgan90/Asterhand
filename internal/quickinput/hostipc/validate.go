package hostipc

import (
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
)

type direction uint8

const (
	dirFromHost direction = iota + 1
	dirFromParent
	dirBoth
)

func (d direction) allows(fromHost bool) bool {
	switch d {
	case dirFromHost:
		return fromHost
	case dirFromParent:
		return !fromHost
	case dirBoth:
		return true
	default:
		return false
	}
}

type fieldMask uint64

const fieldNone fieldMask = 0

const (
	fieldCapture fieldMask = 1 << iota
	fieldNotifications
	fieldNotification
	fieldRunID
	fieldRequest
	fieldSequence
	fieldEpoch
	fieldRevision
	fieldText
	fieldTheme
	fieldLocale
	fieldHome
	fieldAppVersion
	fieldSource
	fieldRuntime
	fieldCode
	fieldVisible
	fieldRecovered
	fieldChatID
	fieldChat
	fieldChatReply
	fieldCommandID
	fieldCommand
	fieldCommandReply
	fieldWindowID
	fieldAnchor
	fieldLogEvent
	fieldActivation
	fieldEditor
	fieldEditorReply
)

// commonFields lists the general control/correlation metadata fields allowed on
// standard (non-strict-projection) v1 messages alongside capability-owned fields.
const commonFields = fieldRequest | fieldSequence | fieldEpoch | fieldRevision | fieldCode | fieldVisible

type kindSpec struct {
	dir      direction
	allowed  fieldMask
	validate func(m Message, fromHost bool) bool
}

// kindValidators declaratively maps every v1 Kind to its direction, exact
// capability field allowlist, and per-Kind payload validator.
var kindValidators = map[Kind]kindSpec{
	// Lifecycle & appearance
	Initialize: {
		dir:      dirFromParent,
		allowed:  commonFields | fieldHome | fieldRecovered | fieldAppVersion | fieldSource | fieldText | fieldTheme | fieldLocale,
		validate: validateInitialize,
	},
	Ready: {
		dir:      dirFromHost,
		allowed:  commonFields | fieldAppVersion | fieldSource | fieldRuntime,
		validate: validateReady,
	},
	Theme: {
		dir:      dirFromParent,
		allowed:  commonFields | fieldTheme,
		validate: validateTheme,
	},
	Locale: {
		dir:      dirFromParent,
		allowed:  commonFields | fieldLocale,
		validate: validateLocale,
	},
	State: {
		dir:     dirFromHost,
		allowed: commonFields,
	},
	Failure: {
		dir:     dirFromHost,
		allowed: commonFields,
	},
	Quit: {
		dir:     dirFromParent,
		allowed: commonFields,
	},

	// Draft editor & snapshots
	Toggle: {
		dir:      dirFromParent,
		allowed:  commonFields,
		validate: validateRequestRequired,
	},
	Snapshot: {
		dir:      dirFromParent,
		allowed:  commonFields,
		validate: validateRequestRequired,
	},
	SnapshotDone: {
		dir:      dirFromHost,
		allowed:  commonFields,
		validate: validateRequestRequired,
	},
	Edit: {
		dir:      dirFromHost,
		allowed:  commonFields | fieldText,
		validate: validateEpochSequence,
	},
	Accepted: {
		dir:      dirFromParent,
		allowed:  commonFields,
		validate: validateEpochSequence,
	},

	// Strict navigation, completion, and activation diagnostics
	OpenQuickInput: {
		dir:      dirFromParent,
		allowed:  fieldRequest,
		validate: validateRequestRequired,
	},
	ReviewApprovals: {
		dir:      dirFromParent,
		allowed:  fieldRequest,
		validate: validateRequestRequired,
	},
	OpenWorkspace: {
		dir:      dirFromParent,
		allowed:  fieldRequest,
		validate: validateRequestRequired,
	},
	OpenInbox: {
		dir:      dirFromParent,
		allowed:  fieldRequest,
		validate: validateRequestRequired,
	},
	ReplyCompleted: {
		dir:     dirFromParent,
		allowed: fieldNone,
	},
	ActivationProgress: {
		dir:      dirFromHost,
		allowed:  fieldRequest | fieldActivation,
		validate: validateActivationProgress,
	},

	// Chat bridge
	ChatCall: {
		dir:      dirFromHost,
		allowed:  commonFields | fieldChatID | fieldChat,
		validate: validateChatCall,
	},
	ChatResult: {
		dir:      dirFromParent,
		allowed:  commonFields | fieldChatID | fieldChatReply,
		validate: validateChatResult,
	},
	ChatChanged: {
		dir:      dirFromParent,
		allowed:  fieldChatID,
		validate: validateChatChanged,
	},

	// Local commands & log window
	CommandCall: {
		dir:      dirFromHost,
		allowed:  commonFields | fieldCommandID | fieldCommand | fieldAnchor,
		validate: validateCommandCall,
	},
	CommandResult: {
		dir:      dirFromParent,
		allowed:  commonFields | fieldCommandID | fieldCommandReply,
		validate: validateCommandResult,
	},
	OpenLog: {
		dir:      dirFromParent,
		allowed:  commonFields | fieldWindowID | fieldRunID | fieldAnchor,
		validate: validateOpenLog,
	},
	LogProgress: {
		dir:      dirFromHost,
		allowed:  commonFields | fieldLogEvent,
		validate: validateLogProgress,
	},

	// Live editors
	EditorCall: {
		dir:      dirFromParent,
		allowed:  commonFields | fieldEditor,
		validate: validateEditorCall,
	},
	EditorResult: {
		dir:      dirFromHost,
		allowed:  commonFields | fieldEditorReply,
		validate: validateEditorResult,
	},

	// Notifications
	NotificationFrame: {
		dir:      dirFromParent,
		allowed:  commonFields | fieldNotifications,
		validate: validateNotificationFrame,
	},
	NotificationEvent: {
		dir:      dirFromHost,
		allowed:  commonFields | fieldNotification,
		validate: validateNotificationEvent,
	},

	// Screen capture & recording (bidirectional, strict projection)
	Capture: {
		dir:      dirBoth,
		allowed:  fieldCapture,
		validate: validateCapture,
	},
}

// Validate runs 2-stage validation: Stage 1 verifies the envelope and global
// bounds; Stage 2 checks direction, capability field allowlist, and per-Kind
// payload invariants so unused fields cannot become accidental extensions.
func (m Message) Validate(fromHost bool) error {
	if err := validateEnvelope(m); err != nil {
		return err
	}
	spec, ok := kindValidators[m.Kind]
	if !ok || !spec.dir.allows(fromHost) {
		return ErrProtocol
	}
	if presentFields(m)&^spec.allowed != 0 {
		return ErrProtocol
	}
	if spec.validate != nil && !spec.validate(m, fromHost) {
		return ErrProtocol
	}
	return nil
}

func validateEnvelope(m Message) error {
	if m.Version != Version || len(m.Session) < 16 || len(m.Session) > 64 || !ValidText(m.Text) {
		return ErrProtocol
	}
	if exceedsEnvelopeBounds(m) {
		return ErrProtocol
	}
	return nil
}

func exceedsEnvelopeBounds(m Message) bool {
	return len(m.Home) > 32768 ||
		len(m.AppVersion) > 64 ||
		len(m.Source) > 64 ||
		len(m.Runtime) > 64 ||
		len(m.Code) > 64 ||
		len(m.Locale) > 32
}

func bitIf(present bool, bit fieldMask) fieldMask {
	if present {
		return bit
	}
	return 0
}

// presentFields returns the bitmask of every non-zero non-envelope field on m.
// Envelope fields (Version, Session, Kind) are validated in Stage 1.
func presentFields(m Message) fieldMask {
	return bitIf(m.Capture != nil, fieldCapture) |
		bitIf(m.Notifications != nil, fieldNotifications) |
		bitIf(m.Notification != nil, fieldNotification) |
		bitIf(m.RunID != "", fieldRunID) |
		bitIf(m.Request != 0, fieldRequest) |
		bitIf(m.Sequence != 0, fieldSequence) |
		bitIf(m.Epoch != 0, fieldEpoch) |
		bitIf(m.Revision != 0, fieldRevision) |
		bitIf(m.Text != "", fieldText) |
		bitIf(m.Theme != "", fieldTheme) |
		bitIf(m.Locale != "", fieldLocale) |
		bitIf(m.Home != "", fieldHome) |
		bitIf(m.AppVersion != "", fieldAppVersion) |
		bitIf(m.Source != "", fieldSource) |
		bitIf(m.Runtime != "", fieldRuntime) |
		bitIf(m.Code != "", fieldCode) |
		bitIf(m.Visible, fieldVisible) |
		bitIf(m.Recovered, fieldRecovered) |
		bitIf(m.ChatID != "", fieldChatID) |
		bitIf(m.Chat != nil, fieldChat) |
		bitIf(m.ChatReply != nil, fieldChatReply) |
		bitIf(m.CommandID != "", fieldCommandID) |
		bitIf(m.Command != nil, fieldCommand) |
		bitIf(m.CommandReply != nil, fieldCommandReply) |
		bitIf(m.WindowID != "", fieldWindowID) |
		bitIf(m.Anchor != nil, fieldAnchor) |
		bitIf(m.LogEvent != nil, fieldLogEvent) |
		bitIf(m.Activation != nil, fieldActivation) |
		bitIf(m.Editor != nil, fieldEditor) |
		bitIf(m.EditorReply != nil, fieldEditorReply)
}

func validateInitialize(m Message, _ bool) bool {
	return m.Home != "" &&
		m.AppVersion != "" &&
		m.Source != "" &&
		m.Epoch != 0 &&
		validTheme(m.Theme) &&
		(m.Locale == "" || i18n.ValidLocale(m.Locale))
}

func validateReady(m Message, _ bool) bool {
	return m.AppVersion != "" && m.Source != "" && m.Runtime != ""
}

func validateTheme(m Message, _ bool) bool {
	return m.Request != 0 && validTheme(m.Theme)
}

func validateLocale(m Message, _ bool) bool {
	return m.Request != 0 && i18n.ValidLocale(m.Locale)
}

func validateRequestRequired(m Message, _ bool) bool {
	return m.Request != 0
}

func validateEpochSequence(m Message, _ bool) bool {
	return m.Epoch != 0 && m.Sequence != 0
}

func validateActivationProgress(m Message, _ bool) bool {
	return m.Request != 0 && m.Activation != nil && m.Activation.valid()
}

func validateChatCall(m Message, _ bool) bool {
	return wire.ValidID(m.ChatID) && m.Chat != nil && m.Chat.Validate() == nil && m.Epoch != 0
}

func validateChatResult(m Message, _ bool) bool {
	return wire.ValidID(m.ChatID) && m.ChatReply != nil
}

func validateChatChanged(m Message, _ bool) bool {
	return m.ChatID == "" || wire.ValidID(m.ChatID)
}

func validateCommandCall(m Message, _ bool) bool {
	if !commandswire.ValidID(m.CommandID) || m.Command == nil || m.Command.Validate() != nil || m.Epoch == 0 {
		return false
	}
	return m.Anchor == nil || (m.Command.Action == "logs" && m.Anchor.Valid())
}

func validateCommandResult(m Message, _ bool) bool {
	return commandswire.ValidID(m.CommandID) && m.CommandReply != nil
}

func validateOpenLog(m Message, _ bool) bool {
	if m.Request == 0 || !commandswire.ValidID(m.WindowID) {
		return false
	}
	if m.RunID != "" && !commandswire.ValidID(m.RunID) {
		return false
	}
	return m.Anchor == nil || m.Anchor.Valid()
}

func validateLogProgress(m Message, _ bool) bool {
	return m.LogEvent != nil && m.LogEvent.Valid()
}

func validateEditorCall(m Message, _ bool) bool {
	return m.Request != 0 && m.Editor != nil && m.Editor.Valid()
}

func validateEditorResult(m Message, _ bool) bool {
	return m.Request != 0 && m.EditorReply != nil && m.EditorReply.ID != ""
}

func validateNotificationFrame(m Message, _ bool) bool {
	return validNotifications(m.Notifications)
}

func validateNotificationEvent(m Message, _ bool) bool {
	return validNotificationEvent(m.Notification)
}

func validateCapture(m Message, fromHost bool) bool {
	return m.Capture.Valid(fromHost)
}
