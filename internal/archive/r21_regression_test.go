package archive

import (
	"strings"
	"testing"
	"time"
)

// A document whose file got a "-2" from freeName keeps its label on an edit.
func TestEditCollidedDocKeepsLabel(t *testing.T) {
	a := openTest(t)
	c, _, _ := a.EnsureChat("1@s.whatsapp.net", "Dana", "dm", "")
	label := DocLabel("report.pdf", 3)
	for _, id := range []string{"D1", "D2"} {
		c.Insert(Row{ID: id, TS: 100}, func(int) Entry {
			return Entry{Sender: "Dana", Text: "cap", DocLabel: label, Omitted: "document omitted"}
		})
		src := a.TmpDir() + "/x" + id
		writeFileT(t, src, "pdf"+id)
		name, err := c.PlaceAttachment(id, src, "00000000-report.pdf")
		t.Logf("%s placed as %s", id, name)
		if err != nil {
			t.Fatal(err)
		}
	}
	c.Flush()
	e, _ := c.Get("D2")
	if e.DocLabel != label || e.Text != "cap" {
		t.Errorf("D2 parsed text %q label %q", e.Text, e.DocLabel)
	}
}

// A document name whose extension is long once encoded can't be placed.
func TestLongExtensionDocName(t *testing.T) {
	name := AttachmentName(3, "document", time.Unix(0, 0), "v1."+strings.Repeat("বাং", 30))
	if len(name) > 255 {
		t.Errorf("attachment name %d bytes", len(name))
	}
}
