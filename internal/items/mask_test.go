package items

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// Each secret in this file is a fake value that the test joins from two parts,
// so no scanner finds a real token in the source.

// fake joins prefix and a payload of n x 4 characters.
func fake(prefix, payload string, n int) string {
	return prefix + strings.Repeat(payload, n)
}

const (
	keyBegin = "-----BEGIN RSA " + "PRIVATE KEY-----"
	keyEnd   = "-----END RSA " + "PRIVATE KEY-----"
)

func setHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func TestMaskText_Patterns(t *testing.T) {
	// A home folder of the process that no row below uses.
	setHome(t, "/opt/hidden-home")

	jwtLower := "eyJ" + "abcdefghijkl" + "." + "abcdefghijkl" + "." + "abcdef"
	jwtMixed := "eyJ" + "hbGciOiJIUzI1NiJ9" + "." + "eyJzdWIiOiJ4In0" + "." + "c2lnNA"
	idLower := "0a1b2c3d-4e5f-6a7b-8c9d-0e1f2a3b4c5d"
	idMixed := "0A1B2C3D-4E5F-6A7B-8C9D-0E1F2A3B4C5D"

	rows := []struct{ name, in, want string }{
		// Marker of the failure tool, as before.
		{"bearer lower", "Authorization: " + "bearer " + fake("", "a1b2", 6), "Authorization: Bearer [REDACTED]"},
		{"bearer mixed", "Authorization: " + "BeArEr " + fake("", "A1b2", 6), "Authorization: Bearer [REDACTED]"},
		{"bearer exact case", "Authorization: Bearer " + fake("", "A1b2", 6), "Authorization: Bearer [REDACTED]"},
		{"jwt lower", "t=" + jwtLower + " end", "t=[jwt:REDACTED] end"},
		{"jwt mixed", "t=" + jwtMixed + " end", "t=[jwt:REDACTED] end"},
		{"cookie lower", "cookie: sid=" + fake("", "ab12", 3) + "; Path=/", "cookie:[REDACTED]; Path=/"},
		{"cookie mixed", "Cookie: SID=" + fake("", "Ab12", 3) + "; Path=/", "cookie:[REDACTED]; Path=/"},
		{"cloud id lower", "cloudid=" + idLower + " ok", "cloudId=[REDACTED:0a1b2c…] ok"},
		{"cloud id mixed", "CloudId: " + idMixed + " ok", "cloudId=[REDACTED:0A1B2C…] ok"},
		{"email lower", "mail jo.doe@example.com now", "mail [email:REDACTED] now"},
		{"email mixed", "mail Jo.Doe@Example.COM now", "mail [email:REDACTED] now"},

		// Private key block.
		{"key lower", "a\n" + strings.ToLower(keyBegin) + "\nabcd\nefgh\n" + strings.ToLower(keyEnd) + "\nb", "a\n[private-key:REDACTED]\nb"},
		{"key mixed", "a\n" + keyBegin + "\nAbCd\neFgH\n" + keyEnd + "\nb", "a\n[private-key:REDACTED]\nb"},
		{"key no end line", "a\n" + keyBegin + "\nAbCd\neFgH\n", "a\n[private-key:REDACTED]"},
		{"key inline", "x " + keyBegin + " AbCd " + keyEnd + " y", "x [private-key:REDACTED] y"},

		// User name and password in a URL. The host stays.
		{"url lower", "git clone https://jo:hunter2@github.com/x/y.git", "git clone https://[REDACTED]@github.com/x/y.git"},
		{"url mixed", "git clone HTTPS://Jo:Hunter2@GitHub.com/x", "git clone HTTPS://[REDACTED]@GitHub.com/x"},
		{"url with port", "http://jo:pw@localhost:3000/x", "http://[REDACTED]@localhost:3000/x"},

		// Access tokens with a known prefix.
		{"ghp lower", "t " + fake("ghp_", "a1b2", 9) + " e", "t [token:REDACTED] e"},
		{"ghp mixed", "t " + fake("ghp_", "A1b2", 9) + " e", "t [token:REDACTED] e"},
		{"gho lower", "t " + fake("gho_", "a1b2", 9) + " e", "t [token:REDACTED] e"},
		{"gho mixed", "t " + fake("GhO_", "A1b2", 9) + " e", "t [token:REDACTED] e"},
		{"ghs lower", "t " + fake("ghs_", "a1b2", 9) + " e", "t [token:REDACTED] e"},
		{"ghs mixed", "t " + fake("ghs_", "A1b2", 9) + " e", "t [token:REDACTED] e"},
		{"github pat lower", "t " + fake("github_pat_", "a1b2", 9) + " e", "t [token:REDACTED] e"},
		{"github pat mixed", "t " + fake("github_pat_", "A1b_", 9) + " e", "t [token:REDACTED] e"},
		{"sk lower", "t " + fake("sk-", "a1b2", 9) + " e", "t [token:REDACTED] e"},
		{"sk mixed", "t " + fake("sk-", "A1b2", 9) + " e", "t [token:REDACTED] e"},
		{"xoxb lower", "t " + fake("xoxb-", "a1b2", 5) + " e", "t [token:REDACTED] e"},
		{"xoxb mixed", "t " + fake("xoxb-", "A1b2", 5) + " e", "t [token:REDACTED] e"},
		{"akia upper", "t " + "AKIA" + "ABCDEFGH12345678" + " e", "t [token:REDACTED] e"},
		{"akia lower", "t " + "akia" + "abcdefgh12345678" + " e", "t [token:REDACTED] e"},
		{"akia mixed", "t " + "AkIa" + "AbCdEfGh12345678" + " e", "t [token:REDACTED] e"},

		// Value after a secret name. The name and the separator stay.
		{"token lower", "token=abc123", "token=[REDACTED]"},
		{"token mixed", "Token=Abc123", "Token=[REDACTED]"},
		{"token upper colon", "TOKEN: abc123 next", "TOKEN: [REDACTED] next"},
		{"password lower", "password: hunter2", "password: [REDACTED]"},
		{"password mixed", "PassWord: Hunter2", "PassWord: [REDACTED]"},
		{"password quoted", `password="a b c" next`, "password=[REDACTED] next"},
		{"secret lower", "secret=s3", "secret=[REDACTED]"},
		{"secret mixed", "Secret=S3", "Secret=[REDACTED]"},
		{"api_key lower", "api_key=k1", "api_key=[REDACTED]"},
		{"api_key mixed", "API_KEY=K1", "API_KEY=[REDACTED]"},
		{"apikey lower", "apikey: k1", "apikey: [REDACTED]"},
		{"apikey mixed", "ApiKey: K1", "ApiKey: [REDACTED]"},
		{"name with prefix", "client_secret=abc&x=1", "client_secret=[REDACTED]&x=1"},
		{"json", `{"token": "abc"}`, `{"token": [REDACTED]}`},
		{"go assign", `password := "abc"`, "password := [REDACTED]"},
		{"token then value on next line", "token:\nabc", "token:\nabc"},

		// Home folder.
		{"home unix lower", "open /users/jo/app/x.go", "open ~/app/x.go"},
		{"home unix mixed", "open /Users/Jo/app/x.go", "open ~/app/x.go"},
		{"home linux lower", "open /home/jo/app/x.go", "open ~/app/x.go"},
		{"home linux mixed", "open /HOME/Jo/app/x.go", "open ~/app/x.go"},
		{"home no tail", "cwd=/Users/jo", "cwd=~"},
		{"home windows lower", `open c:\users\jo\app\x.go`, `open ~\app\x.go`},
		{"home windows mixed", `open C:\Users\Jo\app\x.go`, `open ~\app\x.go`},
		{"home windows slash", `open C:/Users/Jo/app/x.go`, `open ~/app/x.go`},
		{"home in file url", "file:///Users/jo/x", "file://~/x"},
		{"home quoted", `"/Users/jo/x"`, `"~/x"`},
		{"home two in one line", "/Users/a/x and /home/b/y", "~/x and ~/y"},

		// Several kinds in one text.
		{"example", "open /Users/jo/app/x.go: token=abc123", "open ~/app/x.go: token=[REDACTED]"},
		{"token with prefix value", "token=" + fake("ghp_", "a1b2", 9), "token=[REDACTED]"},
		{"token with bearer value", "token: Bearer " + fake("", "a1b2", 6), "token: [REDACTED] [REDACTED]"},
		{"password with email value", "password=jo@example.com", "password=[REDACTED]"},
	}

	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			got := MaskText(r.in)
			if got != r.want {
				t.Errorf("MaskText(%q)\n got: %q\nwant: %q", r.in, got, r.want)
			}
			if again := MaskText(got); again != got {
				t.Errorf("MaskText is not idempotent for %q\n first: %q\nsecond: %q", r.in, got, again)
			}
		})
	}
}

func TestMaskText_ProcessHome(t *testing.T) {
	setHome(t, "/opt/jo")

	rows := []struct{ name, in, want string }{
		{"folder with tail", "open /opt/jo/app/x.go", "open ~/app/x.go"},
		{"folder alone", "cwd=/opt/jo", "cwd=~"},
		{"folder in mixed case", "open /OPT/Jo/app", "open ~/app"},
		{"folder at start", "/opt/jo/x", "~/x"},
		{"folder at line start", "a\n/opt/jo/x", "a\n~/x"},
		{"folder twice", "/opt/jo/a /opt/jo/b /opt/jo/c /opt/jo/d", "~/a ~/b ~/c ~/d"},
		{"folder next to colon", "/opt/jo:/opt/jo/bin", "~:~/bin"},
		{"longer name", "/opt/jonathan/x", "/opt/jonathan/x"},
		{"part of longer path", "/srv/opt/jo/x", "/srv/opt/jo/x"},
		{"file name with the name", "/opt/jo.txt", "/opt/jo.txt"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			got := MaskText(r.in)
			if got != r.want {
				t.Errorf("MaskText(%q)\n got: %q\nwant: %q", r.in, got, r.want)
			}
			if again := MaskText(got); again != got {
				t.Errorf("not idempotent: %q then %q", got, again)
			}
		})
	}
}

func TestMaskText_NoHomeToMask(t *testing.T) {
	for _, home := range []string{"/", ""} {
		setHome(t, home)
		in := "open /usr/local/bin/x and / and /x"
		if got := MaskText(in); got != in {
			t.Errorf("HOME=%q: MaskText(%q) = %q, want the input", home, in, got)
		}
	}
}

func TestMaskText_NoPrivateDataStaysIdentical(t *testing.T) {
	setHome(t, "/opt/hidden-home")

	commit := "0123456789abcdef0123456789abcdef01234567"
	if len(commit) != 40 {
		t.Fatalf("test commit id has %d characters, want 40", len(commit))
	}
	trace := strings.Join([]string{
		"panic: runtime error: index out of range [3] with length 3",
		"",
		"goroutine 1 [running]:",
		"github.com/rnagrodzki/sdlc-plugin/internal/tools.(*shipRunner).step(0xc000123456, {0x1042a1b2c, 0x4})",
		"\tinternal/tools/ship.go:120 +0x1a4",
		"github.com/rnagrodzki/sdlc-plugin/internal/items.TruncateBody(...)",
		"\tinternal/items/mask.go:99 +0x58",
		"main.main()",
		"\tcmd/sdlc/main.go:42 +0x58",
		"exit status 2",
		"at commit " + commit + " on branch feat/committed-item-files",
		"see ./docs/skills/ship.md and ../plugins/sdlc/skills/ship/SKILL.md",
		"call http://localhost:3000/health?retry=3 and https://github.com/rnagrodzki/sdlc-plugin/pull/129",
		"task-1234567890123456789012 and risk-assessment-for-the-new-thing and a bearer of news",
		"max_tokens=100 tokens: 5 secretary: Jo keyboard=us /srv/home/ci/x /opt/Users/jo/x",
		"",
	}, "\n")

	for name, in := range map[string]string{
		"empty":       "",
		"plain":       "The retry does not stop after the last attempt.",
		"stack trace": trace,
		"commit id":   commit,
		"unicode":     "zażółć gęślą jaźń 😀 日本語",
	} {
		t.Run(name, func(t *testing.T) {
			if got := MaskText(in); got != in {
				t.Errorf("MaskText changed text with no private data\n got: %q\nwant: %q", got, in)
			}
		})
	}
}

func TestMaskText_BeforeTruncate_NoPartOfTokenAcrossLimit(t *testing.T) {
	setHome(t, "/opt/hidden-home")

	payload := "a1B2"
	token := fake("ghp_", payload, 9)

	// The token starts 8 bytes before the limit and ends after it.
	s := strings.Repeat("x", BodyMaxBytes-8) + " " + token + " " + strings.Repeat("y", 100)
	out, truncated := TruncateBody(MaskText(s))
	if !truncated {
		t.Fatal("want a truncated body")
	}
	if strings.Contains(out, payload) || strings.Contains(out, "ghp_") {
		t.Errorf("the body holds a part of the token: %q", out[len(out)-120:])
	}
	if len(out) > BodyMaxBytes {
		t.Errorf("len = %d, want at most %d", len(out), BodyMaxBytes)
	}
	if !strings.HasSuffix(out, truncateMarker) {
		t.Errorf("the body does not end with the marker")
	}

	// The marker of the mask is whole when it lies before the limit.
	s = strings.Repeat("x", BodyMaxBytes-200) + " " + token + " " + strings.Repeat("y", 400)
	out, truncated = TruncateBody(MaskText(s))
	if !truncated {
		t.Fatal("want a truncated body")
	}
	if !strings.Contains(out, " [token:REDACTED] ") || strings.Contains(out, payload) {
		t.Errorf("want the mask marker and no part of the token")
	}
}

func TestMaskLine_NoPartOfTokenAcrossLimit(t *testing.T) {
	setHome(t, "/opt/hidden-home")

	payload := "a1B2"
	token := fake("ghp_", payload, 9)
	s := strings.Repeat("x", LineMaxRunes-8) + " " + token + " " + strings.Repeat("y", 100)
	got := MaskLine(s)
	if strings.Contains(got, payload) || strings.Contains(got, "ghp_") {
		t.Errorf("the line holds a part of the token: %q", got[len(got)-30:])
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("want a line that ends with …")
	}
}

func TestTruncateBody_Limits(t *testing.T) {
	tail := "\n" + truncateMarker
	cut := BodyMaxBytes - len(tail)

	t.Run("limit minus one", func(t *testing.T) {
		s := strings.Repeat("a", BodyMaxBytes-1)
		out, truncated := TruncateBody(s)
		if truncated || out != s {
			t.Errorf("want unchanged, got truncated=%v len=%d", truncated, len(out))
		}
	})
	t.Run("limit", func(t *testing.T) {
		s := strings.Repeat("a", BodyMaxBytes)
		out, truncated := TruncateBody(s)
		if truncated || out != s {
			t.Errorf("want unchanged, got truncated=%v len=%d", truncated, len(out))
		}
	})
	t.Run("limit plus one", func(t *testing.T) {
		s := strings.Repeat("a", BodyMaxBytes+1)
		out, truncated := TruncateBody(s)
		if !truncated {
			t.Fatal("want truncated")
		}
		if want := strings.Repeat("a", cut) + tail; out != want {
			t.Errorf("out has len %d, want %d with the marker line at the end", len(out), len(want))
		}
		if len(out) > BodyMaxBytes {
			t.Errorf("len = %d, want at most %d", len(out), BodyMaxBytes)
		}
	})
	t.Run("marker is a line of its own", func(t *testing.T) {
		s := strings.Repeat("a\n", BodyMaxBytes)
		out, _ := TruncateBody(s)
		lines := strings.Split(out, "\n")
		if lines[len(lines)-1] != truncateMarker {
			t.Errorf("last line = %q, want the marker", lines[len(lines)-1])
		}
		if lines[len(lines)-2] == "" {
			t.Errorf("a blank line stands before the marker")
		}
	})
	t.Run("4-byte character across the cut", func(t *testing.T) {
		for offset := 1; offset <= 3; offset++ {
			s := strings.Repeat("a", cut-offset) + "😀" + strings.Repeat("b", BodyMaxBytes)
			out, truncated := TruncateBody(s)
			if !truncated {
				t.Fatal("want truncated")
			}
			if strings.Contains(out, "😀") {
				t.Errorf("offset %d: the character must go as a whole", offset)
			}
			if !utf8.ValidString(out) {
				t.Errorf("offset %d: out is not valid UTF-8", offset)
			}
			if len(out) > BodyMaxBytes {
				t.Errorf("offset %d: len = %d, want at most %d", offset, len(out), BodyMaxBytes)
			}
			if !strings.HasSuffix(out, tail) {
				t.Errorf("offset %d: want the marker line at the end", offset)
			}
		}
	})
	t.Run("4-byte character before the cut", func(t *testing.T) {
		s := strings.Repeat("a", cut-4) + "😀" + strings.Repeat("b", BodyMaxBytes)
		out, _ := TruncateBody(s)
		if want := strings.Repeat("a", cut-4) + "😀" + tail; out != want {
			t.Errorf("the character must stay as a whole")
		}
	})
}

func TestMaskLine_Limits(t *testing.T) {
	setHome(t, "/opt/hidden-home")

	t.Run("limit minus one", func(t *testing.T) {
		s := strings.Repeat("a", LineMaxRunes-1)
		if got := MaskLine(s); got != s {
			t.Errorf("want unchanged, got %d runes", utf8.RuneCountInString(got))
		}
	})
	t.Run("limit", func(t *testing.T) {
		s := strings.Repeat("a", LineMaxRunes)
		if got := MaskLine(s); got != s {
			t.Errorf("want unchanged, got %d runes", utf8.RuneCountInString(got))
		}
	})
	t.Run("limit plus one", func(t *testing.T) {
		s := strings.Repeat("a", LineMaxRunes+1)
		got := MaskLine(s)
		if want := strings.Repeat("a", LineMaxRunes-1) + "…"; got != want {
			t.Errorf("got %d runes, want %d with … at the end", utf8.RuneCountInString(got), LineMaxRunes)
		}
	})
	t.Run("4-byte character at the limit", func(t *testing.T) {
		s := strings.Repeat("a", LineMaxRunes-2) + "😀" + "bb"
		got := MaskLine(s)
		if want := strings.Repeat("a", LineMaxRunes-2) + "😀" + "…"; got != want {
			t.Errorf("the character must stay as a whole\n got: %q", got[len(got)-12:])
		}
		if !utf8.ValidString(got) {
			t.Errorf("not valid UTF-8")
		}
		s = strings.Repeat("a", LineMaxRunes-1) + "😀" + "bb"
		got = MaskLine(s)
		if want := strings.Repeat("a", LineMaxRunes-1) + "…"; got != want {
			t.Errorf("the character must go as a whole")
		}
	})
	t.Run("lines are joined with a space", func(t *testing.T) {
		for in, want := range map[string]string{
			"a\nb":        "a b",
			"a\r\nb":      "a b",
			"a\rb":        "a b",
			"a\u2028b":    "a b",
			"a\u2029b":    "a b",
			"a\u0085b":    "a b",
			"a\nb\nc\n":   "a b c ",
			"no break":    "no break",
			"tab\tstays":  "tab\tstays",
			"a\n\nb":      "a  b",
			"line1\nline": "line1 line",
		} {
			if got := MaskLine(in); got != want {
				t.Errorf("MaskLine(%q) = %q, want %q", in, got, want)
			}
		}
	})
	t.Run("masks before it joins", func(t *testing.T) {
		in := "see\n" + keyBegin + "\nAbCd\n" + keyEnd + "\nend"
		if got, want := MaskLine(in), "see [private-key:REDACTED] end"; got != want {
			t.Errorf("MaskLine = %q, want %q", got, want)
		}
	})
	t.Run("example", func(t *testing.T) {
		in := "open /Users/jo/app/x.go: token=abc123"
		if got, want := MaskLine(in), "open ~/app/x.go: token=[REDACTED]"; got != want {
			t.Errorf("MaskLine = %q, want %q", got, want)
		}
	})
	t.Run("idempotent", func(t *testing.T) {
		in := "a\nb token=abc " + strings.Repeat("z", 2*LineMaxRunes)
		once := MaskLine(in)
		if twice := MaskLine(once); twice != once {
			t.Errorf("not idempotent")
		}
	})
}

// A message that copies text masks it first. Each place of the plan calls
// MaskLine, so one fake token per kind of copied text is enough here.
func TestMaskLine_CopiedTexts(t *testing.T) {
	setHome(t, "/opt/hidden-home")

	token := fake("ghp_", "a1B2", 9)
	for name, in := range map[string]string{
		"git error":    "fatal: unable to access 'https://jo:" + token + "@github.com/x/y.git/': error",
		"system error": "open /Users/jo/.sdlc-v2/items/20261214T005639Z-a1b2c3.md: permission denied token=" + token,
		"file name":    "20261214T005639Z-a1b2c3 " + token + ".md",
		"title":        "Fix the retry, key " + token,
	} {
		t.Run(name, func(t *testing.T) {
			got := MaskLine(in)
			if strings.Contains(got, "a1B2") || strings.Contains(got, "/Users/jo") {
				t.Errorf("MaskLine kept private data: %q", got)
			}
		})
	}
}

func TestTruncateMarker_NamesTheLimit(t *testing.T) {
	want := fmt.Sprintf("[The text was truncated at %d KiB.]", BodyMaxBytes>>10)
	if truncateMarker != want {
		t.Errorf("truncateMarker = %q, want %q", truncateMarker, want)
	}
}
