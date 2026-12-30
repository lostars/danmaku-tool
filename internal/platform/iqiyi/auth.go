package iqiyi

import (
	"crypto/md5"
	"encoding/hex"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const (
	xorKey          int64 = 0x75706971676c
	segmentInterval       = 60
	segmentSalt           = "cbzuw1259a"
	signSecret            = "howcuteitis"
	signKey               = "secret_key"
)

// ParseNumber 将字符tvId/albumId 转为数字id
func (c *Client) ParseNumber(id string) int64 {
	num, err := strconv.ParseInt(id, 36, 64)
	if err != nil || num < 0 {
		return 0
	}
	val := num ^ xorKey
	if val < 900000 {
		val = 100 * (val + 900000)
	}
	return val
}

func buildSegmentURL(tvID int64, segment int) string {
	// https://cmts.iqiyi.com/bullet/11/00/103411100_60_1_d5a87c30.br
	path1 := "00"
	path2 := "00"
	tvIDStr := strconv.FormatInt(tvID, 10)
	l := len(tvIDStr)
	if l >= 4 {
		path1 = tvIDStr[l-4 : l-2]
	}
	if l >= 2 {
		path2 = tvIDStr[l-2:]
	}

	intervalStr := strconv.Itoa(segmentInterval)
	segmentStr := strconv.Itoa(segment)

	sum := md5.Sum([]byte(tvIDStr + "_" + intervalStr + "_" + segmentStr + segmentSalt))
	hash := hex.EncodeToString(sum[:])
	if len(hash) >= 8 {
		hash = hash[len(hash)-8:]
	}

	var sb strings.Builder
	sb.Grow(80)
	sb.WriteString("https://cmts.iqiyi.com/bullet/")
	sb.WriteString(path1)
	sb.WriteByte('/')
	sb.WriteString(path2)
	sb.WriteByte('/')
	sb.WriteString(tvIDStr)
	sb.WriteByte('_')
	sb.WriteString(intervalStr)
	sb.WriteByte('_')
	sb.WriteString(segmentStr)
	sb.WriteByte('_')
	sb.WriteString(hash)
	sb.WriteString(".br")
	return sb.String()
}

func (c *Client) sign(params url.Values) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if k == "sign" {
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)

	var sb strings.Builder
	sb.Grow(len(keys) * 24)
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte('&')
		}
		sb.WriteString(k)
		sb.WriteByte('=')
		if vals := params[k]; len(vals) > 0 {
			sb.WriteString(vals[0])
		}
	}
	sb.WriteByte('&')
	sb.WriteString(signKey)
	sb.WriteByte('=')
	sb.WriteString(signSecret)

	hash := md5.Sum([]byte(sb.String()))
	return strings.ToUpper(hex.EncodeToString(hash[:]))
}
