package iphone

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// A bMessage is how Bluetooth's message profile (MAP 1.4, 3.1.3) wraps a
// text: cards that say who it is from and to, around the text.

// parseBMessage is who a message is from and what it says.
func parseBMessage(b string) (from, name, text string, ok bool) {
	var lines []string
	envelope, card, body := false, false, false
	for line := range strings.Lines(b) {
		line = strings.TrimRight(line, "\r\n")
		word := strings.ToUpper(strings.TrimSpace(line))
		if body {
			if strings.HasPrefix(word, "END:MSG") && !strings.HasPrefix(line, " ") {
				body = false
			} else {
				lines = append(lines, unstuff(line))
			}
			continue
		}
		switch word {
		case "BEGIN:BMSG":
			ok = true
		case "BEGIN:BENV":
			envelope = true
		case "BEGIN:VCARD":
			card = true
		case "END:VCARD":
			card = false
		case "BEGIN:MSG":
			body = true
		default:
			key, value, _ := strings.Cut(strings.TrimSpace(line), ":")
			key, _, _ = strings.Cut(strings.ToUpper(key), ";")
			if !card || envelope || value == "" { // the first card, outside the envelope, is the sender's
				continue
			}
			switch key {
			case "TEL", "EMAIL":
				if len(value) > 2 && value[1] == ':' { // the iPhone marks its addresses: "7:+15550142"
					value = value[2:]
				}
				if from == "" {
					from = address(value)
				}
			case "FN":
				name = value
			case "N":
				if name == "" {
					last, first, _ := strings.Cut(value, ";")
					first, _, _ = strings.Cut(first, ";")
					name = strings.TrimSpace(first + " " + last)
				}
			}
		}
	}
	return from, name, strings.TrimRight(strings.Join(lines, "\n"), "\n"), ok
}

// token is whether a line of text could be taken for one of the wrapping's.
func token(line string) bool {
	line = strings.ToUpper(strings.TrimLeft(line, " "))
	return strings.HasPrefix(line, "BEGIN:") || strings.HasPrefix(line, "END:")
}

func unstuff(line string) string {
	if strings.HasPrefix(line, " ") && token(line) {
		return line[1:]
	}
	return line
}

// newBMessage wraps text for the one address it goes to.
func newBMessage(to, text string) (string, error) {
	if !answerable(to) || len(to) > 254 || strings.IndexFunc(to, func(r rune) bool { return r <= ' ' || r == 127 || strings.ContainsRune(";:,\\", r) }) >= 0 {
		return "", fmt.Errorf("%q can't be written to", to)
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("the message is empty")
	}
	card := "TEL:" + to
	if strings.Contains(to, "@") {
		card = "EMAIL:7:" + to // the iPhone drops the first two letters of an e-mail address
	}
	var msg strings.Builder
	msg.WriteString("BEGIN:MSG\r\n")
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\x00", "").Replace(text)
	for line := range strings.SplitSeq(text, "\n") {
		if token(line) {
			line = " " + line
		}
		msg.WriteString(line + "\r\n")
	}
	msg.WriteString("END:MSG\r\n")
	return strings.Join([]string{
		"BEGIN:BMSG", "VERSION:1.0", "STATUS:UNREAD", "TYPE:SMS_GSM", "FOLDER:telecom/msg/outbox",
		"BEGIN:VCARD", "VERSION:2.1", "N:;;;;", "TEL:", "END:VCARD",
		"BEGIN:BENV",
		"BEGIN:VCARD", "VERSION:2.1", "N:;;;;", card, "END:VCARD",
		"BEGIN:BBODY", "CHARSET:UTF-8", fmt.Sprintf("LENGTH:%d", msg.Len()), "",
	}, "\r\n") + msg.String() + "END:BBODY\r\nEND:BENV\r\nEND:BMSG\r\n", nil
}

// mapTime reads "20261230T211600", the phone's own time unless it says which.
func mapTime(s string) (time.Time, bool) {
	for _, layout := range []string{"20060102T150405Z0700", "20060102T150405"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
