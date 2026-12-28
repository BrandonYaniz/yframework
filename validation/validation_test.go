package validation

import (
	"testing"
	"time"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

func TestCollectorDeterministicAggregation(t *testing.T) {
	c := New()
	c.Required("name", "   ")
	c.MinLen("title", "ab", 3)
	c.MaxLen("slug", "abcdef", 4)
	c.BetweenLen("code", "x", 2, 5)
	c.PositiveInt("limit", 0)
	c.NonNegativeInt("idle", -1)
	c.PositiveDuration("timeout", 0)
	c.NonNegativeDuration("ttl", -time.Second)
	OneOf(c, "mode", "turbo", "normal", "reduced", "hold")

	if !c.HasErrors() {
		t.Fatalf("expected errors")
	}
	if c.Len() != 9 {
		t.Fatalf("got %d errors, want 9", c.Len())
	}

	err := c.Err()
	if !yerrors.IsCode(err, yerrors.CodeValidationFailed) {
		t.Fatalf("expected CodeValidationFailed, got %v", err)
	}
	fields := yerrors.FieldsOf(err)
	wantCodes := []string{
		"required",
		"min_length",
		"max_length",
		"length_out_of_range",
		"must_be_positive",
		"must_be_non_negative",
		"must_be_positive",
		"must_be_non_negative",
		"invalid_choice",
	}
	for i, want := range wantCodes {
		if fields[i].Code != want {
			t.Errorf("field[%d] (%s): got code %q, want %q", i, fields[i].Field, fields[i].Code, want)
		}
	}
}

func TestUnicodeLengthCounting(t *testing.T) {
	c := New()
	c.BetweenLen("word", "café", 4, 4) // 4 runes, 5 UTF-8 bytes
	if c.HasErrors() {
		t.Fatalf("expected rune count 4 to pass, got %v", c.Err())
	}
}

func TestStrictNumericParsingRejectsTrailingGarbage(t *testing.T) {
	badInts := []string{"", " 42", "42 ", "123abc", "12.3", "99999999999999999999999"}
	for _, s := range badInts {
		if _, err := ParseIntStrict(s); err == nil {
			t.Errorf("ParseIntStrict(%q) should have failed", s)
		}
	}
	if v, err := ParseIntStrict("-42"); err != nil || v != -42 {
		t.Fatalf("ParseIntStrict(-42) = (%d, %v)", v, err)
	}

	badFloats := []string{"", " 1.5", "1.5 ", "1.5px", "NaN", "Inf", "-Inf"}
	for _, s := range badFloats {
		if _, err := ParseFloatStrict(s); err == nil {
			t.Errorf("ParseFloatStrict(%q) should have failed", s)
		}
	}
	if v, err := ParseFloatStrict("3.25"); err != nil || v != 3.25 {
		t.Fatalf("ParseFloatStrict(3.25) = (%f, %v)", v, err)
	}
}

func TestEmailIdentifierAndOrigin(t *testing.T) {
	c := New()
	c.Email("good", "user@example.com")
	c.Email("bad_name", "Bob <user@example.com>")
	c.Email("bad_space", " user@example.com ")
	c.Email("bad_domain", "user@localhost")

	c.Identifier("good_id", "article.article_list-v1")
	c.Identifier("bad_upper", "ArticleList")
	c.Identifier("bad_empty", "")

	c.Origin("good_origin", "https://www.archivenine.com:8443")
	c.Origin("bad_path", "https://www.archivenine.com/admin")
	c.Origin("bad_scheme", "ftp://example.com")
	c.Origin("bad_user", "https://u:p@example.com")

	fields := c.Fields()
	if len(fields) != 8 {
		t.Fatalf("expected 8 failures, got %d: %+v", len(fields), fields)
	}
}
