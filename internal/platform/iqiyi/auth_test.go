package iqiyi

import (
	"net/url"
	"strconv"
	"testing"
)

// legacyParseNumber preserves the original binary-string XOR implementation to verify equivalence.
func legacyParseNumber(id string) int64 {
	num, err := strconv.ParseInt(id, 36, 64)
	if err != nil {
		return 0
	}
	numBinary := strconv.FormatInt(num, 2)
	keyBinary := strconv.FormatInt(xorKey, 2)

	reverse := func(s string) []byte {
		r := []byte(s)
		for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
			r[i], r[j] = r[j], r[i]
		}
		return r
	}
	numBits := reverse(numBinary)
	keyBits := reverse(keyBinary)

	maxLen := max(len(numBits), len(keyBits))
	resultBits := make([]byte, 0, maxLen)
	for i := range maxLen {
		var numBit, keyBit byte = '0', '0'
		if i < len(numBits) {
			numBit = numBits[i]
		}
		if i < len(keyBits) {
			keyBit = keyBits[i]
		}
		if numBit == keyBit {
			resultBits = append(resultBits, '0')
		} else {
			resultBits = append(resultBits, '1')
		}
	}
	for i, j := 0, len(resultBits)-1; i < j; i, j = i+1, j-1 {
		resultBits[i], resultBits[j] = resultBits[j], resultBits[i]
	}
	if len(resultBits) == 0 {
		return 0
	}
	val, _ := strconv.ParseInt(string(resultBits), 2, 64)
	if val < 900000 {
		val = 100 * (val + 900000)
	}
	return val
}

func TestParseNumberEquivalence(t *testing.T) {
	c := &Client{}
	samples := []string{
		"19rrk2gwkw",
		"19rrk2hct9",
		"15qrt88gex9",
		"19rxbvawhg",
		"0",
		"1",
		"zzzzz",
		"invalid!id",
		"",
	}
	for _, s := range samples {
		got := c.ParseNumber(s)
		want := legacyParseNumber(s)
		if got != want {
			t.Fatalf("ParseNumber(%q) = %d, want %d", s, got, want)
		}
	}
	for i := range int64(5000) {
		s := strconv.FormatInt(i*9973, 36)
		if got, want := c.ParseNumber(s), legacyParseNumber(s); got != want {
			t.Fatalf("ParseNumber(%q) = %d, want %d", s, got, want)
		}
	}
}

func TestBuildSegmentURLAndSign(t *testing.T) {
	got := buildSegmentURL(103411100, 1)
	want := "https://cmts.iqiyi.com/bullet/11/00/103411100_60_1_d5a87c30.br"
	if got != want {
		t.Fatalf("buildSegmentURL = %q, want %q", got, want)
	}

	c := &Client{}
	params := url.Values{
		"album_id":  {"123"},
		"timestamp": {"1700000000000"},
		"sign":      {"ignored"},
	}
	sig := c.sign(params)
	if len(sig) != 32 {
		t.Fatalf("unexpected sign length: %q", sig)
	}
}

func BenchmarkParseNumber(b *testing.B) {
	c := &Client{}
	for b.Loop() {
		_ = c.ParseNumber("19rrk2gwkw")
	}
}
