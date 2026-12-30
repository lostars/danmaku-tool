package bilibili

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

func (c *Client) setToken(ctx context.Context) error {
	const keyURL = "https://api.bilibili.com/x/web-interface/nav"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, keyURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Cookie", c.Cookie)
	resp, err := c.DoReq(req)
	if err != nil {
		return err
	}
	defer func() {
		utils.DrainBody(resp.Body)
		_ = resp.Body.Close()
	}()

	var nav navInfo
	if err := utils.DecodeOKResp(resp, &nav); err != nil {
		return err
	}
	if nav.Code != 0 {
		if nav.Code == -101 {
			utils.WarnLog(string(danmaku.Bilibili), "bilibili not login, less danmaku displayed")
		} else {
			return fmt.Errorf("[%s] get nav fail: %v %s", danmaku.Bilibili, nav.Code, nav.Message)
		}
	}
	matchImg := tokenRegex.FindStringSubmatch(nav.Data.WbiImg.ImgURL)
	matchSub := tokenRegex.FindStringSubmatch(nav.Data.WbiImg.SubURL)
	if len(matchImg) <= 1 || len(matchSub) <= 1 {
		return fmt.Errorf("wrong img url token %s", nav.Data.WbiImg.ImgURL)
	}
	c.keys.Store(&wbiKeys{
		imgKey: matchImg[1],
		subKey: matchSub[1],
	})

	return nil
}

var tokenRegex = regexp.MustCompile(`bfs/wbi/(.{32})\..{3}`)

type navInfo struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		WbiImg struct {
			ImgURL string `json:"img_url"`
			SubURL string `json:"sub_url"`
		} `json:"wbi_img"`
	} `json:"data"`
}

func (c *Client) sign(values url.Values) (url.Values, error) {
	keys := c.keys.Load()
	if keys == nil || len(keys.imgKey)+len(keys.subKey) < 64 {
		return nil, errors.New("bilibili wbi keys not initialized")
	}

	var err error
	values, err = removeUnwantedChars(values, '!', '\'', '(', ')', '*')
	if err != nil {
		return nil, err
	}
	values.Set("wts", strconv.FormatInt(time.Now().Unix(), 10))

	var mixin [32]byte
	wbi := keys.imgKey + keys.subKey
	for i := range mixin {
		mixin[i] = wbi[mixinKeyEncTab[i]]
	}
	hash := md5.Sum([]byte(values.Encode() + string(mixin[:]))) // Calculate w_rid
	values.Set("w_rid", hex.EncodeToString(hash[:]))

	return values, nil
}

var mixinKeyEncTab = [...]int{
	46, 47, 18, 2, 53, 8, 23, 32,
	15, 50, 10, 31, 58, 3, 45, 35,
	27, 43, 5, 49, 33, 9, 42, 19,
	29, 28, 14, 39, 12, 38, 41, 13,
	37, 48, 7, 16, 24, 55, 40, 61,
	26, 17, 0, 1, 60, 51, 30, 4,
	22, 25, 54, 21, 56, 59, 6, 63,
	57, 62, 11, 36, 20, 34, 44, 52,
}

func removeUnwantedChars(v url.Values, chars ...byte) (url.Values, error) {
	b := []byte(v.Encode())
	for _, c := range chars {
		b = bytes.ReplaceAll(b, []byte{c}, nil)
	}
	s, err := url.ParseQuery(string(b))
	if err != nil {
		return nil, err
	}
	return s, nil
}
