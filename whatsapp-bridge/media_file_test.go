package main

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTwoVideosFromTheSameSecondGetDifferentPaths(t *testing.T) {
	dir := t.TempDir()
	first, _, err := mediaPaths(dir, "video_20261229_055448.mp4", "3ABC484031C423B045F8")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := mediaPaths(dir, "video_20261229_055448.mp4", "3A97600333DD81B75D68")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("both messages map to %s", first)
	}
	if want := filepath.Join(dir, "video_20261229_055448_3ABC484031C423B045F8.mp4"); first != want {
		t.Fatalf("got %s, want %s", first, want)
	}
}

func TestMediaNamesKeepTheExtensionAndFitTheFilesystem(t *testing.T) {
	for _, c := range []struct{ filename, id, want string }{
		{"План.pdf", "3A01", "План_3A01.pdf"},
		{"no extension", "3A01", "no extension_3A01"},
		{"a.b/c.pdf", "3A01", "c_3A01.pdf"},
		{"x.pdf", "../3A/01", "x____3A_01.pdf"},
	} {
		got, _, err := mediaPaths("/base", c.filename, c.id)
		if err != nil || got != "/base/"+c.want {
			t.Errorf("%q: got %q, %v", c.filename, got, err)
		}
	}
	long, _, err := mediaPaths("/base", strings.Repeat("Ж", 120)+".docx", "3ABC484031C423B045F8")
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(long)
	if len("whatsapp_"+name) > 255 || !utf8.ValidString(name) || !strings.HasSuffix(name, "_3ABC484031C423B045F8.docx") {
		t.Fatalf("bad long name %q (%d bytes)", name, len(name))
	}
}

func TestMediaNamesStillRefuseTraversalAndEmptyNames(t *testing.T) {
	for _, filename := range []string{"", "..", "../../etc/passwd", "/etc/passwd"} {
		if got, _, err := mediaPaths("/base", filename, "3A01"); err == nil {
			t.Errorf("%q was accepted as %q", filename, got)
		}
	}
}

func TestAnOldCachedFileIsReusedOnlyForTheMessageItBelongsTo(t *testing.T) {
	dir := t.TempDir()
	owner, other := []byte("first video"), []byte("other video")
	ownerSum, otherSum := sha256.Sum256(owner), sha256.Sum256(other)
	old := filepath.Join(dir, "video_1.mp4")
	if err := os.WriteFile(old, owner, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := cachedMedia(dir, "video_1.mp4", "A1", ownerSum[:]); !ok || got != old {
		t.Fatalf("owner: %q %v", got, ok)
	}
	if got, ok := cachedMedia(dir, "video_1.mp4", "B2", otherSum[:]); ok {
		t.Fatalf("the other message was given %q", got)
	}
	named := filepath.Join(dir, "video_1_B2.mp4")
	if err := os.WriteFile(named, other, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := cachedMedia(dir, "video_1.mp4", "B2", otherSum[:]); !ok || got != named {
		t.Fatalf("named: %q %v", got, ok)
	}
}

func TestTheContractNeverReportsAnotherMessagesFile(t *testing.T) {
	dir := t.TempDir()
	chat := "77000000001@s.whatsapp.net"
	mustWrite(t, dir+"/whatsapp/"+chat+"/video_1.mp4")
	sum := sha256.Sum256([]byte("a different video"))
	m := ArrivedMessage{ID: "B2", ChatJID: chat, Sender: "77000000001", Timestamp: time.Unix(0, 0),
		MediaType: "video", Filename: "video_1.mp4", FileSHA256: sum[:]}
	if f := toContractMessage(m, "", dir, dir+"/whatsapp").Files[0]; f.Path != nil || !f.Pending {
		t.Fatalf("reported another message's file: %+v", f)
	}
}
