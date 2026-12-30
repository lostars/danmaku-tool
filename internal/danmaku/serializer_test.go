package danmaku

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestXMLSerializeDeserializeRoundTrip(t *testing.T) {
	dir := t.TempDir()
	xmlPersist := &DataXMLPersist{Indent: true}
	input := &SerializerData{
		Platform:  Bilibili,
		FullPath:  dir,
		Filename:  "ep100",
		SeasonID:  "ss1",
		EpisodeID: "ep100",
		Data: []*StandardDanmaku{
			{OffsetMills: 1500, Mode: NormalMode, Color: WhiteColor, FontSize: 25, Content: "第一条弹幕"},
			{OffsetMills: 4250, Mode: TopMode, Color: 0xFF0000, FontSize: 0, Content: "顶部红字 & <tag>"},
		},
	}

	if err := xmlPersist.Serialize(input); err != nil {
		t.Fatalf("XML Serialize failed: %v", err)
	}

	xmlPath := filepath.Join(dir, "ep100.xml")
	got, err := xmlPersist.Deserialize(xmlPath)
	if err != nil {
		t.Fatalf("XML Deserialize failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d items, want 2", len(got))
	}
	if got[0].OffsetMills != 1500 || got[0].Mode != NormalMode || got[0].Color != WhiteColor || got[0].Content != "第一条弹幕" {
		t.Fatalf("unexpected item 0: %+v", got[0])
	}
	if got[1].OffsetMills != 4250 || got[1].Mode != TopMode || got[1].Color != 0xFF0000 || got[1].FontSize != 25 || got[1].Content != "顶部红字 & <tag>" {
		t.Fatalf("unexpected item 1: %+v", got[1])
	}
}

func TestASSSerializeFormat(t *testing.T) {
	dir := t.TempDir()
	assPersist := &DataAssPersist{}
	input := &SerializerData{
		Platform:  Tencent,
		FullPath:  dir,
		Filename:  "v123",
		EpisodeID: "v123",
		ResX:      1920,
		ResY:      1080,
		Data: []*StandardDanmaku{
			{OffsetMills: 0, Mode: NormalMode, Color: WhiteColor, Content: "测试滚动"},
			{OffsetMills: 1500, Mode: TopMode, Color: 0x00FF00, Content: "测试顶部"},
			{OffsetMills: 61500, Mode: BottomMode, Color: 0, Content: "测试底部"},
		},
	}

	if err := assPersist.Serialize(input); err != nil {
		t.Fatalf("ASS Serialize failed: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "v123.ass"))
	if err != nil {
		t.Fatalf("read ass file: %v", err)
	}
	content := string(raw)
	for _, substr := range []string{
		"[Script Info]",
		"Title: v123",
		"PlayResX: 1920",
		"[V4+ Styles]",
		"[Events]",
		`Dialogue: 0,0:00:00.00,0:00:06.00,Medium,,0,0,0,,{\move(2040,15,-120,15,0,6000)\c&HFFFFFF&}测试滚动`,
		`Dialogue: 0,0:00:01.50,0:00:07.50,Medium,,0,0,0,,{\pos(960, 15)\c&H00FF00&}测试顶部`,
		`Dialogue: 0,0:01:01.50,0:01:07.50,Medium,,0,0,0,,{\pos(960, 1065)\c&HFFFFFF&}测试底部`,
	} {
		if !strings.Contains(content, substr) {
			t.Fatalf("ASS output missing expected substring:\n%s\n\ngot:\n%s", substr, content)
		}
	}
}

func BenchmarkNormalConvert(b *testing.B) {
	dms := make([]*StandardDanmaku, 10000)
	for i := range dms {
		dms[i] = &StandardDanmaku{
			OffsetMills: int64(i * 100),
			Mode:        NormalMode,
			Color:       WhiteColor,
			FontSize:    25,
			Content:     "弹幕内容",
		}
	}
	s := &SerializerData{
		Platform:  Bilibili,
		SeasonID:  "123",
		EpisodeID: "456",
		Data:      dms,
	}
	for b.Loop() {
		_ = NormalConvert(s)
	}
}
