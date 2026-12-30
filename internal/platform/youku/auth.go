package youku

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"danmaku-tool/internal/utils"
)

func (c *Client) refreshToken(ctx context.Context) error {
	// cna https://log.mmstat.com/eg.js etag "C2CHIZvOsxUCAQAAAADMJgVh"
	const cnaURL = "https://log.mmstat.com/eg.js"
	cnaReq, err := http.NewRequestWithContext(ctx, http.MethodGet, cnaURL, nil)
	if err != nil {
		return err
	}
	cnaResp, err := c.DoReq(cnaReq)
	if err != nil {
		return err
	}
	defer func() {
		utils.DrainBody(cnaResp.Body)
		_ = cnaResp.Body.Close()
	}()
	if cnaResp.StatusCode != http.StatusOK {
		return fmt.Errorf("refresh token wrong status: %s", cnaResp.Status)
	}
	etags := cnaResp.Header.Values("etag")
	if len(etags) < 1 {
		return errors.New("refresh token not etag header")
	}
	cna := etags[0]

	const api = "https://acs.youku.com/h5/mtop.com.youku.aplatform.weakget/1.0/?jsv=2.5.1&appKey=24679788"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
	if err != nil {
		return err
	}
	req.Header.Set("cookie", "cna="+cna)
	resp, err := c.DoReq(req)
	if err != nil {
		return err
	}
	defer func() {
		utils.DrainBody(resp.Body)
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("refresh token get ticket wrong status: %s", resp.Status)
	}
	cookies := resp.Header.Values("set-cookie")
	if len(cookies) < 2 {
		return errors.New("refresh token get ticket no set-cookie header")
	}
	var (
		token, tokenEnc string
		tkOk, encOk     bool
	)
	for _, cookie := range cookies {
		if tkMatches := tkRegex.FindStringSubmatch(cookie); len(tkMatches) > 1 {
			token = tkMatches[1]
			tkOk = true
		}
		if encTkMatches := encTkRegex.FindStringSubmatch(cookie); len(encTkMatches) > 1 {
			tokenEnc = encTkMatches[1]
			encOk = true
		}
	}
	if !tkOk || !encOk {
		return errors.New("refresh token fail to get tickets")
	}

	c.tokens.Store(&authTokens{
		token:    token,
		tokenEnc: tokenEnc,
		cna:      cna,
	})
	return nil
}

var (
	tkRegex    = regexp.MustCompile(`_m_h5_tk=([a-z0-9]{32}_[0-9]{13});`)
	encTkRegex = regexp.MustCompile(`_m_h5_tk_enc=([a-z0-9]{32});`)
)

const (
	salt               = "MkmC9SoIw6xCkSKHhJ7b5D2r51kBiREr"
	tokenExpireInHours = 1
)

func generateTokenSign(token, t, appKey, data string) string {
	tokenPart := token
	if len(token) >= 32 {
		tokenPart = token[:32]
	}

	sum := md5.Sum([]byte(tokenPart + "&" + t + "&" + appKey + "&" + data))
	return hex.EncodeToString(sum[:])
}

func signPayload() (string, string) {
	msgMap := map[string]any{
		"pid":    0,
		"ctype":  10004,
		"sver":   "3.1.0",
		"cver":   "v1.0",
		"ctime":  time.Now().UnixMilli(),
		"mcount": 1,
		"type":   1,
	}
	msgJSON, _ := json.Marshal(msgMap)
	msg := base64.StdEncoding.EncodeToString(msgJSON)

	sum := md5.Sum([]byte(msg + salt))
	return msg, hex.EncodeToString(sum[:])
}

func (c *Client) setReq(req *http.Request, tk *authTokens) {
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	req.Header.Set("cookie", fmt.Sprintf("_m_h5_tk=%s;_m_h5_tk_enc=%s;cna=%s", tk.token, tk.tokenEnc, tk.cna))
}

func (c *Client) sign(params map[string]any, api apiInfo) (url.Values, string, *authTokens, error) {
	tk := c.tokens.Load()
	if tk == nil {
		return nil, "", nil, errors.New("youku tokens not initialized")
	}

	msg, sign := signPayload()
	params["msg"] = msg
	params["sign"] = sign
	payload, err := json.Marshal(params)
	if err != nil {
		return nil, "", nil, err
	}

	t := strconv.FormatInt(time.Now().UnixMilli(), 10)
	tokenSign := generateTokenSign(tk.token, t, api.key, string(payload))

	urlParams := url.Values{
		"jsv":      {"2.6.1"},
		"appKey":   {api.key},
		"t":        {t},
		"sign":     {tokenSign},
		"api":      {api.api},
		"v":        {"1.0"},
		"type":     {"originaljson"},
		"dataType": {"jsonp"},
		"timeout":  {"20000"},
	}

	return urlParams, string(payload), tk, nil
}

var (
	danmakuList = apiInfo{key: "24679788", api: "mopen.youku.danmu.list"}
	search      = apiInfo{key: "23774304", api: "mtop.youku.soku.yksearch"}
)

type apiInfo struct {
	key string
	api string
}
