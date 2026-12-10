package main

import (
	"slices"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
)

func TestAppLanguagesCatalogRegistered(t *testing.T) {
	langs := mygo.App.Languages()
	for _, want := range []string{"en", "ja", "zh-Hans", "zh-Hant"} {
		if !slices.Contains(langs, want) {
			t.Fatalf("expected registered language %q in %v", want, langs)
		}
	}

	cases := []struct {
		preferred string
		want      string
	}{
		{preferred: "zh-CN", want: "zh-Hans"},
		{preferred: "zh-Hans-CN", want: "zh-Hans"},
		{preferred: "zh-TW", want: "zh-Hant"},
		{preferred: "zh-HK", want: "zh-Hant"},
		{preferred: "ja-JP", want: "ja"},
		{preferred: "en-US", want: "en"},
	}

	for _, tc := range cases {
		if got := i18n.Match([]string{tc.preferred}, langs); got != tc.want {
			t.Fatalf("i18n.Match(%q) = %q, want %q", tc.preferred, got, tc.want)
		}
	}
}
