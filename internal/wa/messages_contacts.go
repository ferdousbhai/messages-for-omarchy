package wa

import (
	"fmt"
	"slices"
	"strings"

	waProto "go.mau.fi/whatsmeow/binary/proto"
)

func extractContactText(m *waProto.Message, pm *ParsedMessage) {
	if contact := m.GetContactMessage(); contact != nil {
		pm.Text = contactDisplayText(contact)
		if v := contact.GetVcard(); strings.TrimSpace(v) != "" {
			name, _ := contactDetails(contact)
			pm.VCard = &VCard{Name: name, Data: v}
		}
		return
	}
	if contacts := m.GetContactsArrayMessage(); contacts != nil {
		pm.Text = contactsArrayDisplayText(contacts)
		if vcard := contactsArrayVCard(contacts); vcard != nil {
			pm.VCard = vcard
		}
	}
}

func contactsArrayVCard(contacts *waProto.ContactsArrayMessage) *VCard {
	var cards []string
	var firstName string
	for _, c := range contacts.GetContacts() {
		v := strings.TrimSpace(c.GetVcard())
		if v == "" {
			continue
		}
		cards = append(cards, v)
		if firstName == "" {
			firstName, _ = contactDetails(c)
		}
	}
	if len(cards) == 0 {
		return nil
	}
	name := firstName
	switch {
	case len(cards) == 1 && name == "":
		name = strings.TrimSpace(contacts.GetDisplayName())
	case len(cards) > 1 && name != "":
		unit := "contact"
		if len(cards)-1 > 1 {
			unit = "contacts"
		}
		name = fmt.Sprintf("%s and %d other %s", name, len(cards)-1, unit)
	case len(cards) > 1:
		name = strings.TrimSpace(contacts.GetDisplayName())
	}
	return &VCard{Name: name, Data: strings.Join(cards, "\n")}
}

func contactDisplayText(contact *waProto.ContactMessage) string {
	name, phones := contactDetails(contact)
	if name == "" && len(phones) == 0 {
		return ""
	}
	return formatContactLine(name, phones)
}

func contactsArrayDisplayText(contacts *waProto.ContactsArrayMessage) string {
	var lines []string
	for _, contact := range contacts.GetContacts() {
		if line := contactDisplayText(contact); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		if name := strings.TrimSpace(contacts.GetDisplayName()); name != "" {
			return "Contacts: " + name
		}
		return ""
	}
	if len(lines) == 1 {
		return lines[0]
	}
	return "Contacts:\n" + strings.Join(lines, "\n")
}

func contactDetails(contact *waProto.ContactMessage) (string, []string) {
	name := strings.TrimSpace(contact.GetDisplayName())
	var phones []string
	for _, line := range unfoldedVCardLines(contact.GetVcard()) {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		field := strings.ToUpper(strings.TrimSpace(strings.Split(key, ";")[0]))
		value = unescapeVCardValue(strings.TrimSpace(value))
		if value == "" {
			continue
		}
		switch field {
		case "FN":
			if name == "" {
				name = value
			}
		case "TEL":
			phones = appendUnique(phones, value)
		}
	}
	return name, phones
}

func unfoldedVCardLines(vcard string) []string {
	raw := strings.Split(strings.ReplaceAll(vcard, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		if line == "" {
			continue
		}
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(lines) > 0 {
			lines[len(lines)-1] += strings.TrimLeft(line, " \t")
			continue
		}
		lines = append(lines, strings.TrimSpace(line))
	}
	return lines
}

var vcardUnescaper = strings.NewReplacer(`\\`, `\`, `\,`, `,`, `\;`, `;`, `\n`, "\n", `\N`, "\n")

func unescapeVCardValue(value string) string {
	return vcardUnescaper.Replace(value)
}

func formatContactLine(name string, phones []string) string {
	switch {
	case name != "" && len(phones) > 0:
		return fmt.Sprintf("Contact: %s (%s)", name, strings.Join(phones, ", "))
	case name != "":
		return "Contact: " + name
	default:
		return "Contact: " + strings.Join(phones, ", ")
	}
}

func appendUnique(values []string, value string) []string {
	if slices.Contains(values, value) {
		return values
	}
	return append(values, value)
}
