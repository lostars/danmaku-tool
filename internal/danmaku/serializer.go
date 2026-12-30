package danmaku

import (
	"bufio"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	"danmaku-tool/internal/config"
	"danmaku-tool/internal/utils"
)

type DataXML struct {
	// root element
	XMLName xml.Name `xml:"i"`
	// metadata
	ChatServer     string           `xml:"chatserver"`
	ChatID         string           `xml:"chatid"`
	Mission        int              `xml:"mission"`
	MaxLimit       int              `xml:"maxlimit"`
	Source         string           `xml:"source"`
	SourceProvider string           `xml:"sourceprovider"`
	DataSize       int              `xml:"datasize"`
	Danmaku        []DataXMLDanmaku `xml:"d"`
}

type DataXMLDanmaku struct {
	// p属性
	Attributes string `xml:"p,attr"`
	Content    string `xml:",chardata"`
}

type DataXMLPersist struct {
	// 缩进
	Indent bool
}

func (x *DataXMLPersist) Deserialize(file string) ([]*StandardDanmaku, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer utils.SafeClose(f)

	var dataXML DataXML
	if err := xml.NewDecoder(bufio.NewReaderSize(f, 64*1024)).Decode(&dataXML); err != nil {
		return nil, err
	}

	result := make([]*StandardDanmaku, 0, len(dataXML.Danmaku))
	for _, d := range dataXML.Danmaku {
		offsetInSeconds, pos, fontSize, color, ok := parseXMLAttrs(d.Attributes)
		if !ok {
			continue
		}
		result = append(result, &StandardDanmaku{
			Content:     d.Content,
			OffsetMills: int64(offsetInSeconds * 1000),
			Mode:        int(pos),
			FontSize:    int32(fontSize),
			Color:       int(color),
		})
	}

	return result, nil
}

func parseXMLAttrs(s string) (offset float64, pos, fontSize, color int64, ok bool) {
	f0, rest, found := strings.Cut(s, ",")
	if !found {
		return 0, 0, 0, 0, false
	}
	f1, rest, found := strings.Cut(rest, ",")
	if !found {
		return 0, 0, 0, 0, false
	}
	f2, rest, found := strings.Cut(rest, ",")
	if !found {
		return 0, 0, 0, 0, false
	}
	f3, _, _ := strings.Cut(rest, ",")

	var err error
	if offset, err = strconv.ParseFloat(f0, 64); err != nil {
		return 0, 0, 0, 0, false
	}
	if pos, err = strconv.ParseInt(f1, 10, 64); err != nil {
		return 0, 0, 0, 0, false
	}
	if fontSize, err = strconv.ParseInt(f2, 10, 64); err != nil {
		return 0, 0, 0, 0, false
	}
	if color, err = strconv.ParseInt(f3, 10, 64); err != nil {
		return 0, 0, 0, 0, false
	}
	return offset, pos, fontSize, color, true
}

func (x *DataXMLPersist) Type() string {
	return XMLSerializer
}

func (x *DataXMLPersist) Serialize(s *SerializerData) error {
	if err := s.CheckPersistPath(); err != nil {
		return err
	}

	data := NormalConvert(s)
	writeFile := filepath.Join(s.FullPath, s.Filename+".xml")

	err := writeFileAtomic(writeFile, func(bw *bufio.Writer) error {
		if _, err := bw.WriteString(xml.Header); err != nil {
			return err
		}
		enc := xml.NewEncoder(bw)
		if x.Indent {
			enc.Indent("", "    ")
		}
		return enc.Encode(data)
	})
	if err != nil {
		return err
	}

	utils.InfoLog(XMLSerializer, "file save success", "file", writeFile)
	return nil
}

func NormalConvert(s *SerializerData) *DataXML {
	source := s.Data
	data := make([]DataXMLDanmaku, 0, len(source))
	platformTag := "[" + string(s.Platform) + "]"
	var buf []byte
	buf = make([]byte, 0, 64)

	// <d p="2.603,1,25,16777215,[tencent]">看看 X2</d>
	// 第几秒/弹幕类型/字体大小/颜色
	for _, v := range source {
		buf = buf[:0]
		buf = strconv.AppendFloat(buf, float64(v.OffsetMills)/1000, 'f', 2, 64)
		buf = append(buf, ',')
		buf = strconv.AppendInt(buf, int64(v.Mode), 10)
		buf = append(buf, ',')
		if v.FontSize > 0 {
			buf = strconv.AppendInt(buf, int64(v.FontSize), 10)
		} else {
			buf = append(buf, '2', '5')
		}
		buf = append(buf, ',')
		buf = strconv.AppendInt(buf, int64(v.Color), 10)
		buf = append(buf, ',')
		buf = append(buf, platformTag...)

		data = append(data, DataXMLDanmaku{
			Attributes: string(buf),
			Content:    v.Content,
		})
	}

	chatID := s.SeasonID + "_" + s.EpisodeID
	return &DataXML{
		ChatServer:     chatID,
		ChatID:         chatID,
		Mission:        0,
		MaxLimit:       2000,
		Source:         "k-v",
		SourceProvider: string(s.Platform),
		DataSize:       len(source),
		Danmaku:        data,
	}
}

const serializerC = "serializer"

func (m *Manager) WriteFile(data *SerializerData) {
	conf := m.cfg.GetPlatformConfig(string(data.Platform))
	if conf == nil {
		return
	}
	// 合并弹幕
	data.Data = MergeDanmaku(data.Data, conf.MergeDanmakuInMills, data.DurationInMills)
	for _, s := range conf.Persists {
		serializer := m.GetSerializer(s)
		if serializer == nil {
			utils.ErrorLog(serializerC, "serializer not impl", "platform", data.Platform, "serializer", s)
			continue
		}

		if err := serializer.Serialize(data); err != nil {
			utils.ErrorLog(serializerC, err.Error(), "platform", data.Platform, "serializer", serializer.Type())
		}
	}
}

func (m *Manager) CheckFile(data *SerializerData) error {
	conf := m.cfg.GetPlatformConfig(string(data.Platform))
	if conf == nil {
		return fmt.Errorf("[%s] config not exist", data.Platform)
	}
	for _, s := range conf.Persists {
		if err := data.CheckExistFile(conf, s); err != nil {
			return err
		}
	}
	return nil
}

func (s SerializerData) CheckExistFile(conf *config.PlatformConfig, ext string) error {
	full := filepath.Join(s.FullPath, s.Filename+"."+ext)
	info, err := os.Stat(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if conf == nil {
		return fmt.Errorf("file [%s] exists", full)
	}
	if !conf.FileExpire(info.ModTime()) {
		return fmt.Errorf("file [%s] exists and not expire", full)
	}
	return nil
}

func (s SerializerData) CheckPersistPath() error {
	if s.FullPath == "" || s.Filename == "" {
		return errors.New("empty save path or filename")
	}

	if _, err := os.Stat(s.FullPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if mkdirErr := os.MkdirAll(s.FullPath, os.ModePerm); mkdirErr != nil {
				return fmt.Errorf("create path %s error: %w", s.FullPath, mkdirErr)
			}
		} else {
			return fmt.Errorf("create path %s error: %w", s.FullPath, err)
		}
	}
	return nil
}

func writeFileAtomic(targetPath string, writeFn func(bw *bufio.Writer) error) (retErr error) {
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".danmaku-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if retErr != nil {
			_ = os.Remove(tmpName)
		}
	}()

	bw := bufio.NewWriterSize(tmp, 64*1024)
	if err := writeFn(bw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := bw.Flush(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, targetPath)
}

type DataAssPersist struct{}

func (a *DataAssPersist) Deserialize(_ string) ([]*StandardDanmaku, error) {
	return nil, fmt.Errorf("%s deserialize not support", a.Type())
}

func (a *DataAssPersist) Type() string {
	return ASSSerializer
}

const assStyleFmt = "Style: %s,%s,%d,&H66FFFFFF,&H66FFFFFF,&H66000000,&H66000000,0,0,0,0,100,100,0,0,1,1.2,0,5,0,0,0,0\n"

func (a *DataAssPersist) Serialize(data *SerializerData) error {
	if err := data.CheckPersistPath(); err != nil {
		return err
	}
	resX, resY := data.ResX, data.ResY
	if resX == 0 || resY == 0 {
		resX = 1920
		resY = 1080
		utils.WarnLog(ASSSerializer, "ass serializer fallback to default resolution", "episodeId", data.EpisodeID)
	}

	font := sysFont[runtime.GOOS]
	if font == "" {
		font = "黑体"
	}
	fontSize := resY / 30
	writeFile := filepath.Join(data.FullPath, data.Filename+".ass")

	err := writeFileAtomic(writeFile, func(bw *bufio.Writer) error {
		if _, err := fmt.Fprintf(bw,
			"[Script Info]\n"+
				"; Generated by danmaku-tool\n"+
				"; https://github.com/lostars/danmaku-tool\n"+
				"Title: %s\n"+
				"ScriptType: v4.00+\n"+
				"PlayResX: %d\n"+
				"PlayResY: %d\n"+
				"Timer: 10.0000\n"+
				"WrapStyle: 2\n"+
				"ScaledBorderAndShadow: no\n\n"+
				"[V4+ Styles]\n"+
				"Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n"+
				assStyleFmt+
				assStyleFmt+
				assStyleFmt+
				assStyleFmt+
				assStyleFmt+
				"\n[Events]\n"+
				"Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text",
			data.EpisodeID, resX, resY,
			"Small", font, fontSize,
			"Medium", font, fontSize+15,
			"Large", font, fontSize+30,
			"Larger", font, fontSize+45,
			"ExtraLarge", font, fontSize+60,
		); err != nil {
			return err
		}

		lineBuf := make([]byte, 0, 160)
		for i, d := range data.Data {
			lineBuf = appendDialogue(lineBuf[:0], d, resX, resY, i)
			if err := bw.WriteByte('\n'); err != nil {
				return err
			}
			if _, err := bw.Write(lineBuf); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	utils.InfoLog(ASSSerializer, "file save success", "file", writeFile)
	return nil
}

func appendDialogue(buf []byte, data *StandardDanmaku, x, y, index int) []byte {
	const (
		assDuration = int64(6000)
		lineHeight  = 30
	)
	// Dialogue: 0,0:00:00.00,0:00:06.00,Medium,,0,0,0,,{\move(2206,30,-286,30,0,6000)\c&HFFFFFF&}华夏男儿必须全力争胜！
	buf = append(buf, "Dialogue: 0,"...)
	buf = appendASSTime(buf, data.OffsetMills)
	buf = append(buf, ',')
	buf = appendASSTime(buf, data.OffsetMills+assDuration)
	buf = append(buf, ",Medium,,0,0,0,,{\\"...)

	textWidth := utf8.RuneCountInString(data.Content) * 30
	switch data.Mode {
	case NormalMode:
		tracks := max(y/lineHeight, 1)
		track := index % tracks
		x1 := x + textWidth
		x2 := -textWidth
		y1 := track*lineHeight + lineHeight/2
		buf = append(buf, "move("...)
		buf = strconv.AppendInt(buf, int64(x1), 10)
		buf = append(buf, ',')
		buf = strconv.AppendInt(buf, int64(y1), 10)
		buf = append(buf, ',')
		buf = strconv.AppendInt(buf, int64(x2), 10)
		buf = append(buf, ',')
		buf = strconv.AppendInt(buf, int64(y1), 10)
		buf = append(buf, ",0,"...)
		buf = strconv.AppendInt(buf, assDuration, 10)
		buf = append(buf, ')')
	case BottomMode:
		buf = append(buf, "pos("...)
		buf = strconv.AppendInt(buf, int64(x/2), 10)
		buf = append(buf, ", "...)
		buf = strconv.AppendInt(buf, int64(y-lineHeight/2), 10)
		buf = append(buf, ')')
	case TopMode:
		buf = append(buf, "pos("...)
		buf = strconv.AppendInt(buf, int64(x/2), 10)
		buf = append(buf, ", "...)
		buf = strconv.AppendInt(buf, int64(lineHeight/2), 10)
		buf = append(buf, ')')
	}

	color := data.Color
	if color <= 0 {
		color = WhiteColor
	}
	buf = append(buf, `\c&H`...)
	buf = appendHex6(buf, color)
	buf = append(buf, "&}"...)
	buf = append(buf, data.Content...)
	return buf
}

func appendASSTime(buf []byte, offsetMills int64) []byte {
	if offsetMills < 0 {
		offsetMills = 0
	}
	totalSec := offsetMills / 1000
	h := totalSec / 3600
	m := (totalSec % 3600) / 60
	s := totalSec % 60
	cs := (offsetMills % 1000) / 10

	buf = strconv.AppendInt(buf, h, 10)
	buf = append(buf, ':')
	buf = appendTwoDigits(buf, m)
	buf = append(buf, ':')
	buf = appendTwoDigits(buf, s)
	buf = append(buf, '.')
	buf = appendTwoDigits(buf, cs)
	return buf
}

func appendTwoDigits(buf []byte, v int64) []byte {
	return append(buf, byte('0'+v/10), byte('0'+v%10))
}

const hexUpper = "0123456789ABCDEF"

func appendHex6(buf []byte, v int) []byte {
	return append(buf,
		hexUpper[(v>>20)&0xF],
		hexUpper[(v>>16)&0xF],
		hexUpper[(v>>12)&0xF],
		hexUpper[(v>>8)&0xF],
		hexUpper[(v>>4)&0xF],
		hexUpper[v&0xF],
	)
}

var sysFont = map[string]string{
	"darwin":  "黑体",
	"linux":   "黑体",
	"windows": "微软雅黑",
}
