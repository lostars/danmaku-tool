package utils

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var htmlTagRegex = regexp.MustCompile("<[^>]*>")

const maxDrainBytes = 4096

func StripHTMLTags(htmlStr string) string {
	if !strings.ContainsRune(htmlStr, '<') {
		return htmlStr
	}
	return htmlTagRegex.ReplaceAllString(htmlStr, "")
}

func SafeClose(c io.Closer) {
	if c == nil {
		return
	}
	if err := c.Close(); err != nil {
		ErrorLog("utils", err.Error())
	}
}

// DrainBody drains a bounded number of remaining bytes from r so keep-alive connections can be reused.
func DrainBody(r io.Reader) {
	if r == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r, maxDrainBytes))
}

// DecodeOKResp validates HTTP 200/201 status and decodes the JSON response body into v.
// Callers are responsible for draining and closing resp.Body.
func DecodeOKResp(resp *http.Response, v any) error {
	if resp == nil {
		return errors.New("nil http response")
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("error http status: %s", resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return err
	}
	return nil
}

func NoneNumberNorEmpty(str string) bool {
	if str == "" {
		return false
	}
	_, err := strconv.ParseInt(str, 10, 64)
	return err != nil
}
