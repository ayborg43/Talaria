package mailbox

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestCleanSentKeepsOnlyTheirOwnWords(t *testing.T) {
	long := "Thanks for sending this over. I read it twice and the second section is the one I would change, so let me know if that works."
	for _, c := range []struct {
		name, in string
		want     []string // all must be in the output
		not      []string // none may be
	}{
		{"a reply is cut at the quote", "Hi Amina,\n\n" + long + "\n\nOn Thu, 22 Oct 2026 at 09:30, Amina Bello <amina@acme.example> wrote:\n> the budget is 5,000,000\n> call me on 0803 123 4567",
			[]string{"Hi <name>,", "second section"}, []string{"Amina", "budget", "wrote", "0803", "acme"}},
		{"a signature is cut", long + "\n\nBest,\nTunde\n-- \nTunde Ade, CFO\n+234 803 123 4567", []string{"Best,"}, []string{"CFO", "234"}},
		{"quoted lines are dropped", long + "\n> something they said earlier that is long enough to count on its own\nMore from me.", []string{"More from me."}, []string{"something they said"}},
		{"links, addresses and numbers are masked", long + " See https://acme.example/pay?id=991 or mail bola@acme.example, account 0123456789.",
			[]string{"<link>", "<email>", "<number>"}, []string{"acme.example", "0123456789", "991"}},
		{"a forward has nothing of theirs", "FYI\n\n---------- Forwarded message ----------\nFrom: Someone <s@x.example>\nSubject: private", nil, nil},
		{"too short to show a style", "ok thanks!", nil, nil},
		{"only numbers", "1234 5678 9012 3456 7890 1234 5678 9012 3456", nil, nil},
		{"greetings with no name stay", "Hello team,\n\n" + long, []string{"Hello team,"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := CleanSent(c.in)
			if len(c.want) == 0 && len(c.not) == 0 {
				if got != "" {
					t.Fatalf("expected nothing, got %q", got)
				}
				return
			}
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Fatalf("missing %q in %q", w, got)
				}
			}
			for _, n := range c.not {
				if strings.Contains(got, n) {
					t.Fatalf("%q should be gone from %q", n, got)
				}
			}
		})
	}
	if got := CleanSent(strings.Repeat("a long line of their own words. ", 60)); len([]rune(got)) > sampleMaxChars+1 {
		t.Fatalf("one message should be cut to %d characters, got %d", sampleMaxChars, len([]rune(got)))
	}
}

func TestTheSentFolderIsFoundByMarkOrByName(t *testing.T) {
	for _, c := range []struct {
		name string
		in   []listEntry
		want string
	}{
		{"marked", []listEntry{{name: "INBOX"}, {name: "Outbox"}, {attrs: []string{`\sent`}, name: "Verzonden"}}, "Verzonden"},
		{"by name", []listEntry{{name: "INBOX"}, {name: "Sent Items"}}, "Sent Items"},
		{"gmail", []listEntry{{name: "INBOX"}, {attrs: []string{`\noselect`}, name: "[Gmail]"}, {name: "[Gmail]/Sent Mail"}}, "[Gmail]/Sent Mail"},
		{"the mark wins over a name", []listEntry{{name: "Sent"}, {attrs: []string{`\sent`}, name: "Gesendet"}}, "Gesendet"},
		{"none", []listEntry{{name: "INBOX"}, {name: "Archive"}}, ""},
	} {
		if got := sentFolder(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func sentMessage(subject, body string) string {
	return crlf(fmt.Sprintf("From: me@example.com\nTo: someone@acme.example\nSubject: %s\nDate: Thu, 22 Oct 2026 09:30:00 +0000\nContent-Type: text/plain; charset=utf-8\n\n%s\n", subject, body))
}

func TestSentSamplesReadsOnlyTheSentFolderAndOnlyTheirWords(t *testing.T) {
	f, s := newFake(t)
	own := "Thanks for sending this over, I read it twice and the second section is the one I would change."
	f.with(func() {
		for i := uint32(1); i <= 5; i++ {
			f.msgs[i] = sentMessage(fmt.Sprintf("Re: plan %d", i), fmt.Sprintf("Hi Amina,\n\n%s Point %d.\n\nOn Thu, Amina wrote:\n> secret figures", own, i))
		}
		f.msgs[6] = sentMessage("Automatic reply: away", "I am out of the office until Monday and will reply to your message when I am back at my desk.")
		f.msgs[7] = sentMessage("ok", "ok thanks")
		f.search = []uint32{1, 2, 3, 4, 5, 6, 7}
	})
	got, err := s.SentSamples(context.Background(), 30, 365)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("want the 5 real messages (not the automatic reply or the short one), got %d: %q", len(got), got)
	}
	if !strings.Contains(got[0], "Point 5") || !strings.Contains(got[4], "Point 1") {
		t.Fatalf("newest first: %q", got)
	}
	for _, g := range got {
		if strings.Contains(g, "secret figures") || strings.Contains(g, "Amina") {
			t.Fatalf("someone else's words or name reached the samples: %q", g)
		}
	}
	// It looked in Sent, not the inbox, and changed nothing.
	sawSent := false
	for _, c := range f.commands() {
		if strings.Contains(c, "EXAMINE") {
			if !strings.Contains(c, "Sent") {
				t.Fatalf("read a folder that is not Sent: %s", c)
			}
			sawSent = true
		}
		if strings.Contains(c, "SELECT") || strings.Contains(c, "STORE") || strings.Contains(c, "APPEND") || (strings.Contains(c, "FETCH") && !strings.Contains(c, "PEEK")) {
			t.Fatalf("a command that could change mail: %s", c)
		}
	}
	if !sawSent {
		t.Fatal("never opened the Sent folder")
	}
}

func TestSentSamplesStopsAtTheNumberAsked(t *testing.T) {
	f, s := newFake(t)
	f.with(func() {
		for i := uint32(1); i <= 12; i++ {
			f.msgs[i] = sentMessage("hello", fmt.Sprintf("A message that is long enough to tell something about how I write, number %d, with a full sentence.", i))
			f.search = append(f.search, i)
		}
	})
	got, err := s.SentSamples(context.Background(), 4, 0)
	if err != nil || len(got) != 4 {
		t.Fatalf("%d samples, err %v", len(got), err)
	}
	if !strings.Contains(got[0], "number 12") {
		t.Fatalf("newest first: %q", got[0])
	}
}

func TestSentSamplesSaysSoWhenThereIsNoSentFolder(t *testing.T) {
	f, s := newFake(t)
	f.with(func() { f.folders = []string{`(\HasNoChildren) "/" INBOX`} })
	if _, err := s.SentSamples(context.Background(), 10, 0); err == nil || !strings.Contains(err.Error(), "no Sent folder") {
		t.Fatalf("err = %v", err)
	}
}
