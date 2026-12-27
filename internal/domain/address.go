package domain

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

var ErrInvalidAddress = errors.New("届け先を正しく入力してください")

var (
	postalCode  = regexp.MustCompile(`^[0-9]{7}$`)
	phoneNumber = regexp.MustCompile(`^0[0-9]{9,10}$`)
	prefectures = strings.Fields(`北海道 青森県 岩手県 宮城県 秋田県 山形県 福島県 茨城県 栃木県 群馬県 埼玉県 千葉県 東京都 神奈川県
		新潟県 富山県 石川県 福井県 山梨県 長野県 岐阜県 静岡県 愛知県 三重県 滋賀県 京都府 大阪府 兵庫県 奈良県 和歌山県
		鳥取県 島根県 岡山県 広島県 山口県 徳島県 香川県 愛媛県 高知県 福岡県 佐賀県 長崎県 熊本県 大分県 宮崎県 鹿児島県 沖縄県`)
)

// Address は届け先。
type Address struct {
	Recipient  string `json:"recipient"`
	PostalCode string `json:"postal_code"`
	Prefecture string `json:"prefecture"`
	Line1      string `json:"line1"`
	Line2      string `json:"line2"`
	Phone      string `json:"phone"`
}

// Validate は、前後の空白を除き、発送できる形かを確かめる。
func (a Address) Validate() (Address, error) {
	for _, s := range []*string{&a.Recipient, &a.PostalCode, &a.Prefecture, &a.Line1, &a.Line2, &a.Phone} {
		*s = strings.TrimSpace(*s)
	}
	known := false
	for _, p := range prefectures {
		known = known || p == a.Prefecture
	}
	if !known || !postalCode.MatchString(a.PostalCode) || !phoneNumber.MatchString(a.Phone) ||
		!between(a.Recipient, 1, 60) || !between(a.Line1, 1, 200) || !between(a.Line2, 0, 200) {
		return a, ErrInvalidAddress
	}
	return a, nil
}

func between(s string, lo, hi int) bool {
	n := utf8.RuneCountInString(s)
	return lo <= n && n <= hi
}
