package danmaku

import (
	"testing"

	"danmaku-tool/internal/config"
)

func TestGenDandanAttribute(t *testing.T) {
	d := &StandardDanmaku{
		OffsetMills: 12345,
		Mode:        NormalMode,
		Color:       WhiteColor,
	}
	if got, want := d.GenDandanAttribute(), "12.35,1,16777215,0"; got != want {
		t.Fatalf("GenDandanAttribute() = %q, want %q", got, want)
	}
	if got, want := d.GenDandanAttribute("extra"), "12.35,1,16777215,0,extra"; got != want {
		t.Fatalf("GenDandanAttribute(extra) = %q, want %q", got, want)
	}
}

func TestMergeDanmaku(t *testing.T) {
	dms := []*StandardDanmaku{
		{OffsetMills: 500, Content: "hello"},
		{OffsetMills: 800, Content: "hello"},  // same bucket duplicate
		{OffsetMills: 1200, Content: "hello"}, // adjacent bucket duplicate
		{OffsetMills: 3500, Content: "hello"}, // new bucket, keep
		{OffsetMills: 600, Content: "world"},
	}

	merged := MergeDanmaku(dms, 1000, 10000)
	if len(merged) != 3 {
		t.Fatalf("got %d merged danmaku, want 3", len(merged))
	}
	if merged[0].Content != "hello" || merged[1].Content != "hello" || merged[2].Content != "world" {
		t.Fatalf("unexpected merged sequence: %+v", merged)
	}
}

func TestClearTitleAndMatchSeason(t *testing.T) {
	if got := ClearTitle(`<em class="keyword">凡人</em>修仙传：星海飞驰!`); got != "凡人修仙传星海飞驰" {
		t.Fatalf("ClearTitle = %q", got)
	}
	if got := MatchSeason("刺客伍六七 第五季"); got != 5 {
		t.Fatalf("MatchSeason(第五季) = %d, want 5", got)
	}
	if got := MatchSeason("某动漫 第12季"); got != 12 {
		t.Fatalf("MatchSeason(第12季) = %d, want 12", got)
	}
	if got := ClearTitleAndSeason("刺客伍六七 第五季"); got != "刺客伍六七" {
		t.Fatalf("ClearTitleAndSeason = %q, want 刺客伍六七", got)
	}
}

func TestMatchParamMatch(t *testing.T) {
	cfg := &config.DanmakuConfig{
		Tokenizer: config.TokenizerConfig{
			TitleMatchList: []config.TitleMatchRule{
				{Title: "伍六七之记忆碎片", Replacement: "刺客伍六七第五季", Platform: "bilibili"},
			},
		},
	}
	cfg.BuildIndexes()

	p := MatchParam{
		Title:          "刺客伍六七",
		SeasonID:       5,
		ProductionYear: 2024,
		Mode:           Equals,
		Platform:       Bilibili,
		CheckEm:        true,
	}
	ok := p.Match(cfg, InternalMatchParam{
		Title: `<em class="keyword">伍六七</em>之记忆碎片`,
		Year:  2024,
	})
	if !ok {
		t.Fatalf("expected title match rule to succeed")
	}
}

func BenchmarkGenDandanAttribute(b *testing.B) {
	d := &StandardDanmaku{
		OffsetMills: 123456,
		Mode:        NormalMode,
		Color:       WhiteColor,
	}
	for b.Loop() {
		_ = d.GenDandanAttribute()
	}
}

func BenchmarkMergeDanmaku(b *testing.B) {
	dms := make([]*StandardDanmaku, 20000)
	for i := range dms {
		dms[i] = &StandardDanmaku{
			OffsetMills: int64(i * 50),
			Content:     "测试弹幕内容",
			Mode:        NormalMode,
			Color:       WhiteColor,
		}
	}
	for b.Loop() {
		_ = MergeDanmaku(dms, 1000, 1000000)
	}
}
