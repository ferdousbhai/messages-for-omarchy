package wa

import (
	"strings"

	waProto "go.mau.fi/whatsmeow/binary/proto"
)

// ParsedCallEvent is a call record from the phone's call log.
type ParsedCallEvent struct {
	Video        bool
	DurationSecs int64
	Participants int // the others in the call
}

func extractCallLog(m *waProto.Message, pm *ParsedMessage) {
	call := m.GetCallLogMesssage()
	if call == nil {
		return
	}
	n := 0
	for _, p := range call.GetParticipants() {
		if p != nil && strings.TrimSpace(p.GetJID()) != "" {
			n++
		}
	}
	pm.Call = &ParsedCallEvent{Video: call.GetIsVideo(), DurationSecs: call.GetDurationSecs(), Participants: n}
}
