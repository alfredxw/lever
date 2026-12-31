package notes

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWithStableIDHandlesExistingYAML(t *testing.T) {
	for _, header := range []string{"id:\ntags: [a]", "{title: Draft, tags: [a]}"} {
		source := "---\n" + header + "\n---\n\nBody"
		updated, err := WithStableID("Original.md", source)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := Decode("Moved.md", updated)
		if err != nil || doc.ID != DeriveID("Original.md") || doc.DerivedID ||
			doc.Markdown != "Body" || !strings.Contains(doc.RawFrontmatter, "tags: [a]") {
			t.Fatalf("moved note: %+v, %v", doc, err)
		}
		if again, err := WithStableID("Moved.md", updated); err != nil || again != updated {
			t.Fatalf("rewrote stable note: %q, %v", again, err)
		}
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	id := "11111111-1111-1111-1111-111111111111"
	taskID := "22222222-2222-2222-2222-222222222222"
	doc := Document{
		ID:       id,
		Title:    "Q4 Plan",
		Project:  "lever",
		Markdown: "# Goals\n\n- [ ] Ship Markdown notes <!-- lever:task=" + taskID + " -->\n\nBody paragraph",
	}
	encoded, err := Encode(doc)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if !strings.HasPrefix(encoded, "---\n") {
		t.Fatalf("expected YAML frontmatter, got:\n%s", encoded)
	}
	decoded, err := Decode("Q4 Plan.md", encoded)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if decoded.ID != doc.ID || decoded.Title != doc.Title || decoded.Project != doc.Project || decoded.Markdown != doc.Markdown {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, doc)
	}
	// Re-encoding must be byte-for-byte idempotent.
	encoded2, err := Encode(decoded)
	if err != nil {
		t.Fatalf("Encode 2: %v", err)
	}
	if encoded2 != encoded {
		t.Fatalf("Encode not idempotent:\nfirst:\n%s\nsecond:\n%s", encoded, encoded2)
	}
}

func TestDecodePlainExternalMarkdown(t *testing.T) {
	raw := "# External Spec\r\n\r\n- item 1\r\n- item 2\r\n"
	doc, err := Decode("docs/My Spec.md", raw)
	if err != nil {
		t.Fatalf("Decode external md: %v", err)
	}
	if doc.ID != DeriveID("docs/My Spec.md") {
		t.Fatalf("ID = %q, want %q", doc.ID, DeriveID("docs/My Spec.md"))
	}
	if doc.Title != "My Spec" {
		t.Fatalf("Title = %q, want My Spec", doc.Title)
	}
	if doc.Markdown != "# External Spec\n\n- item 1\n- item 2" {
		t.Fatalf("Markdown = %q", doc.Markdown)
	}
}

func TestTasksMarkersLinksAndTaskSection(t *testing.T) {
	taskA := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	taskB := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	noteRef := "cccccccc-cccc-cccc-cccc-cccccccccccc"
	sessRef := "dddddddd-dddd-dddd-dddd-dddddddddddd"
	runRef := "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"
	img1 := ".assets/" + strings.Repeat("1", 64)
	img2 := ".assets/" + strings.Repeat("2", 64)
	imgSub := ".assets/" + strings.Repeat("3", 64)
	boardPrev := ".assets/" + strings.Repeat("4", 64)
	boardScene := ".assets/" + strings.Repeat("5", 64)

	md := strings.Join([]string{
		"# Sprint [@Alice](lever-agent:agent_alice)",
		"",
		"- [ ] Parent task with [@Thread](lever-session:" + sessRef + "?run=" + runRef + ") <!-- lever:task=" + taskA + " -->",
		"",
		"  ![first.png|420|center](" + img1 + ` "First")`,
		"  [![Architecture](" + boardPrev + ")](" + boardScene + ")",
		"  ![second.png](" + img2 + ")",
		"",
		"  - [x] Nested subtask [@Bob](lever-agent:agent_bob) <!-- lever:task=" + taskB + " -->",
		"    ![nested.png](" + imgSub + ")",
		"",
		"```markdown",
		"- [ ] Fake task inside code fence <!-- lever:task=" + taskA + " -->",
		"```",
		"",
		"See [@Other](lever-note:" + noteRef + ")",
	}, "\n")

	markers, err := Markers(md)
	if err != nil {
		t.Fatalf("Markers: %v", err)
	}
	if len(markers) != 2 || markers[taskA].Done || !markers[taskB].Done {
		t.Fatalf("unexpected markers: %+v", markers)
	}
	tasks := Tasks(md)
	if len(tasks) != 2 {
		t.Fatalf("len(tasks) = %d, want 2", len(tasks))
	}
	if tasks[0].ID != taskA || tasks[0].AgentID != "agent_alice" || tasks[0].Title != "Parent task with @Thread" {
		t.Fatalf("tasks[0] = %+v", tasks[0])
	}
	if tasks[1].ID != taskB || tasks[1].AgentID != "agent_bob" || !tasks[1].Done || tasks[1].Title != "Nested subtask" {
		t.Fatalf("tasks[1] = %+v", tasks[1])
	}

	if got := Links(md); !slices.Equal(got, []string{noteRef}) {
		t.Fatalf("Links = %v, want [%s]", got, noteRef)
	}
	if got := SessionLinks(md); !slices.Equal(got, []string{sessRef}) {
		t.Fatalf("SessionLinks = %v, want [%s]", got, sessRef)
	}

	imgs := TaskImages(md, taskA)
	if len(imgs) != 3 {
		t.Fatalf("TaskImages len = %d, got %+v", len(imgs), imgs)
	}
	if imgs[0].Path != img1 || imgs[0].Name != "first.png" ||
		imgs[1].Path != boardPrev || imgs[1].Name != "Architecture.png" ||
		imgs[2].Path != img2 || imgs[2].Name != "second.png" {
		t.Fatalf("unexpected TaskImages order/values: %+v", imgs)
	}

	refText := ReferenceText(md, taskA)
	if !strings.Contains(refText, "[session:"+sessRef+" run:"+runRef+"]") {
		t.Fatalf("ReferenceText missing session/run anchor: %s", refText)
	}
	if strings.Contains(refText, "Nested subtask") || strings.Contains(refText, "lever:task=") {
		t.Fatalf("ReferenceText leaked nested subtask or comment: %s", refText)
	}

	toggled, ok := SetTaskDone(md, taskA, true)
	if !ok {
		t.Fatal("SetTaskDone returned false")
	}
	m2, err := Markers(toggled)
	if err != nil || !m2[taskA].Done {
		t.Fatalf("SetTaskDone did not mark task done: err=%v markers=%+v", err, m2)
	}

	renewed := RenewTasks(toggled)
	m3, err := Markers(renewed)
	if err != nil || len(m3) != 2 || m3[taskA].Title != "" || m3[taskB].Title != "" {
		t.Fatalf("RenewTasks did not replace IDs: err=%v markers=%+v", err, m3)
	}
	for id, mk := range m3 {
		if mk.Done {
			t.Fatalf("RenewTasks kept done=true on %s", id)
		}
	}
}

func TestMergeLineLevel(t *testing.T) {
	base := "line 1\nline 2\nline 3\nline 4"
	local := "line 1 edited\nline 2\nline 3\nline 4"
	remote := "line 1\nline 2\nline 3\nline 4 edited"

	merged, err := Merge(base, local, remote)
	if err != nil {
		t.Fatalf("Merge disjoint: %v", err)
	}
	want := "line 1 edited\nline 2\nline 3\nline 4 edited"
	if merged != want {
		t.Fatalf("merged = %q, want %q", merged, want)
	}

	// Identical changes resolve cleanly.
	same, err := Merge(base, local, local)
	if err != nil || same != local {
		t.Fatalf("Merge identical: got %q err=%v", same, err)
	}

	// Overlapping edits on the same line return ErrConflict.
	_, err = Merge(base, "line 1 local\nline 2\nline 3\nline 4", "line 1 remote\nline 2\nline 3\nline 4")
	if err != ErrConflict {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
}

func TestMigrateLegacyXMLDir(t *testing.T) {
	dir := t.TempDir()
	noteID := "11111111-2222-3333-4444-555555555555"
	taskID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	linkNoteID := "99999999-8888-7777-6666-555555555555"
	sessID := "12345678-1234-1234-1234-1234567890ab"
	imgHash := ".assets/" + strings.Repeat("a", 64)
	boardPrev := ".assets/" + strings.Repeat("b", 64)
	boardScene := ".assets/" + strings.Repeat("c", 64)

	xmlSource := `<?xml version="1.0" encoding="UTF-8"?>
<lever-note format="1" id="` + noteID + `">
  <title>Legacy Roadmap</title>
  <project>lever</project>
  <body>
    <block type="heading" attrs="{&quot;level&quot;:2}">
      <node type="text"><text>Overview</text></node>
    </block>
    <block type="callout" attrs="{&quot;tone&quot;:&quot;yellow&quot;}">
      <node type="paragraph">
        <node type="text"><text>Watch out</text></node>
      </node>
    </block>
    <block type="columns">
      <node type="noteColumn">
        <node type="paragraph"><node type="text"><text>Left col</text></node></node>
      </node>
      <node type="noteColumn">
        <node type="paragraph"><node type="text"><text>Right col</text></node></node>
      </node>
    </block>
    <block type="bulletList">
      <node type="listItem">
        <node type="paragraph" attrs="{&quot;taskId&quot;:&quot;` + taskID + `&quot;,&quot;done&quot;:true}">
          <node type="text"><text>Ship migration </text></node>
          <node type="agentMention" attrs="{&quot;agentId&quot;:&quot;ag1&quot;,&quot;label&quot;:&quot;Codex&quot;}"></node>
        </node>
      </node>
    </block>
    <block type="paragraph">
      <node type="noteLink" attrs="{&quot;id&quot;:&quot;` + linkNoteID + `&quot;,&quot;label&quot;:&quot;Design&quot;}"></node>
      <node type="text"><text> </text></node>
      <node type="conversationLink" attrs="{&quot;id&quot;:&quot;` + sessID + `&quot;,&quot;label&quot;:&quot;Thread&quot;}"></node>
    </block>
    <block type="noteAsset" attrs="{&quot;path&quot;:&quot;` + imgHash + `&quot;,&quot;name&quot;:&quot;shot.png&quot;,&quot;caption&quot;:&quot;UI&quot;,&quot;image&quot;:true,&quot;width&quot;:480,&quot;align&quot;:&quot;center&quot;}"></block>
    <block type="noteWhiteboard" attrs="{&quot;title&quot;:&quot;Flow&quot;,&quot;previewPath&quot;:&quot;` + boardPrev + `&quot;,&quot;scenePath&quot;:&quot;` + boardScene + `&quot;}"></block>
  </body>
</lever-note>
`
	xmlFile := filepath.Join(dir, "Legacy Roadmap.xml")
	if err := os.WriteFile(xmlFile, []byte(xmlSource), 0600); err != nil {
		t.Fatal(err)
	}

	count, err := MigrateLegacyXMLDir(dir)
	if err != nil {
		t.Fatalf("MigrateLegacyXMLDir: %v", err)
	}
	if count != 1 {
		t.Fatalf("migrated count = %d, want 1", count)
	}
	if _, err := os.Stat(xmlFile); !os.IsNotExist(err) {
		t.Fatalf("expected original xml moved to backup, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, LegacyXMLBackupDir, "Legacy Roadmap.xml")); err != nil {
		t.Fatalf("expected backup xml: %v", err)
	}

	mdBytes, err := os.ReadFile(filepath.Join(dir, "Legacy Roadmap.md"))
	if err != nil {
		t.Fatalf("read migrated md: %v", err)
	}
	doc, err := Decode("Legacy Roadmap.md", string(mdBytes))
	if err != nil {
		t.Fatalf("Decode migrated md: %v", err)
	}
	if doc.ID != noteID || doc.Title != "Legacy Roadmap" || doc.Project != "lever" {
		t.Fatalf("metadata mismatch: %+v", doc)
	}
	for _, want := range []string{
		"## Overview",
		"> [!WARNING]\n> Watch out",
		"Left col",
		"Right col",
		"- [x] Ship migration [@Codex](lever-agent:ag1) <!-- lever:task=" + taskID + " -->",
		"[@Design](lever-note:" + linkNoteID + ")",
		"[@Thread](lever-session:" + sessID + ")",
		`![shot.png|480|center](` + imgHash + ` "UI")`,
		"[![Flow](" + boardPrev + ")](" + boardScene + ")",
	} {
		if !strings.Contains(doc.Markdown, want) {
			t.Errorf("migrated markdown missing %q:\n%s", want, doc.Markdown)
		}
	}

	// Second migration run must be a no-op.
	count2, err := MigrateLegacyXMLDir(dir)
	if err != nil || count2 != 0 {
		t.Fatalf("second migration count=%d err=%v", count2, err)
	}
}

func TestEncodePreservesUnknownFrontmatterKeysAndComments(t *testing.T) {
	raw := strings.Join([]string{
		"---",
		"# Obsidian frontmatter",
		"tags:",
		"  - roadmap",
		"  - q4",
		"aliases:",
		"  - Quarter Plan",
		"title: Old Title",
		"author: Alice # keep inline comment",
		"meta:",
		"  published: true",
		"  priority: 1",
		"---",
		"",
		"# Body",
		"",
		"Hello world",
		"",
	}, "\n")

	doc, err := Decode("notes/q4.md", raw)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if doc.Title != "Old Title" {
		t.Fatalf("Title = %q, want Old Title", doc.Title)
	}
	if doc.RawFrontmatter == "" {
		t.Fatalf("expected RawFrontmatter to be captured")
	}

	doc.Title = "Updated Title"
	doc.Project = "lever"
	encoded, err := Encode(doc)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	for _, want := range []string{
		"# Obsidian frontmatter",
		"tags:\n  - roadmap\n  - q4",
		"aliases:\n  - Quarter Plan",
		"title: Updated Title",
		"author: Alice # keep inline comment",
		"published: true",
		"priority: 1",
		"id: " + doc.ID,
		"project: lever",
	} {
		if !strings.Contains(encoded, want) {
			t.Errorf("encoded missing %q:\n%s", want, encoded)
		}
	}
	if strings.Count(encoded, "---\n") != 2 {
		t.Fatalf("expected exactly 2 frontmatter delimiters, got:\n%s", encoded)
	}

	// Clearing project removes project while keeping all custom keys.
	doc2, err := Decode("notes/q4.md", encoded)
	if err != nil {
		t.Fatalf("Decode 2: %v", err)
	}
	doc2.Project = ""
	encoded2, err := Encode(doc2)
	if err != nil {
		t.Fatalf("Encode 2: %v", err)
	}
	if strings.Contains(encoded2, "project:") {
		t.Fatalf("expected cleared project to be omitted:\n%s", encoded2)
	}
	if !strings.Contains(encoded2, "tags:\n  - roadmap\n  - q4") || !strings.Contains(encoded2, "author: Alice # keep inline comment") {
		t.Fatalf("custom frontmatter lost on second encode:\n%s", encoded2)
	}
}
