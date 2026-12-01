package phone

import (
	"strings"
	"testing"
)

func TestParseRecipients(t *testing.T) {
	joined, nums, err := ParseRecipients("+1555, 800900 ,+1555")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if joined != "+1555,800900,+1555" || len(nums) != 3 {
		t.Errorf("got %q %v", joined, nums)
	}
	for _, bad := range []string{"", "  ", "ab", "12", "+", "1 2 3", "-n", "123;456", "+34 600"} {
		if _, _, err := ParseRecipients(bad); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestCheckBody(t *testing.T) {
	if err := CheckBody("hola"); err != nil {
		t.Errorf("a normal body was refused: %v", err)
	}
	if err := CheckBody(strings.Repeat("ñ", MaxBodyRunes)); err != nil {
		t.Errorf("a body of exactly MaxBodyRunes characters was refused: %v", err)
	}
	for _, bad := range []string{"", "  \n", strings.Repeat("a", MaxBodyRunes+1)} {
		if err := CheckBody(bad); err == nil {
			t.Errorf("accepted a body of %d bytes", len(bad))
		}
	}
}
