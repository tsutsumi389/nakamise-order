package domain

import (
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrInvalidOptions は、商品の選択肢への答えの誤り。
var ErrInvalidOptions = errors.New("商品の選択肢を、案内に合わせて選ぶか入力してください")

// Option は、注文のときにお客さまが選ぶか、文字を入力すること。のしや名入れなど。
type Option struct {
	Name      string
	Required  bool
	Text      bool             // 文字を入力する。false なら Choices から選ぶ
	Choices   map[string]int64 // 選べるものと、1点ごとに加わる額
	MaxLength int              // 文字数の上限
	Extra     int64            // 文字を入力したときに、1点ごとに加わる額
}

// Answer は、選択肢への答え。
type Answer struct {
	Option string `json:"option"`
	Value  string `json:"value"`
	Extra  int64  `json:"extra_yen,omitempty"`
	Text   bool   `json:"text,omitempty"`
}

// Customization は、明細のうち、同じ答えの分。
type Customization struct {
	Quantity int64    `json:"quantity"`
	Answers  []Answer `json:"answers,omitempty"`
}

// Customize は、答えを選択肢と照らし合わせ、額を入れて、同じ答えをまとめる。
// 答えの数の合計は quantity と同じにする。何も選んでいなければ空を返す。
func Customize(options []Option, quantity int64, in []Customization) ([]Customization, error) {
	if len(in) == 0 {
		in = []Customization{{Quantity: quantity}}
	}
	var res []Customization
	var sum int64
	for _, c := range in {
		// 数を超えたらすぐに断る。分け方の数も quantity までになり、大量に送られても重くならない。
		if sum += c.Quantity; c.Quantity < 1 || c.Quantity > MaxQuantity || sum > quantity {
			return nil, ErrInvalidOptions
		}
		answers, ok := check(options, c.Answers)
		if !ok {
			return nil, ErrInvalidOptions
		}
		if i := slices.IndexFunc(res, func(r Customization) bool { return slices.Equal(r.Answers, answers) }); i >= 0 {
			res[i].Quantity += c.Quantity
			continue
		}
		res = append(res, Customization{Quantity: c.Quantity, Answers: answers})
	}
	if sum != quantity {
		return nil, ErrInvalidOptions
	}
	if len(res) == 1 && len(res[0].Answers) == 0 {
		return nil, nil
	}
	return res, nil
}

// check は、1点分の答えを確かめ、選択肢の順に並べて額を入れる。
func check(options []Option, in []Answer) (res []Answer, ok bool) {
	given := map[string]string{}
	for _, a := range in {
		if _, dup := given[a.Option]; dup {
			return nil, false
		}
		given[a.Option] = strings.TrimSpace(strings.ReplaceAll(a.Value, "\r\n", "\n"))
	}
	for _, o := range options {
		value := given[o.Name]
		delete(given, o.Name)
		if value == "" {
			if o.Required {
				return nil, false
			}
			continue
		}
		extra := o.Extra
		if o.Text {
			if utf8.RuneCountInString(value) > o.MaxLength || strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) {
				return nil, false
			}
		} else if extra, ok = o.Choices[value]; !ok {
			return nil, false
		}
		res = append(res, Answer{Option: o.Name, Value: value, Extra: extra, Text: o.Text})
	}
	return res, len(given) == 0 // 知らない選択肢への答えは受けない
}

// extraOf は、選んだことで加わる額の合計。
func extraOf(list []Customization) (n int64) {
	for _, c := range list {
		for _, a := range c.Answers {
			n += a.Extra * c.Quantity
		}
	}
	return n
}

// sameAnswers は、額を除いて、同じ答えかを返す。
func sameAnswers(a, b []Customization) bool {
	return slices.EqualFunc(a, b, func(a, b Customization) bool {
		return a.Quantity == b.Quantity && slices.EqualFunc(a.Answers, b.Answers, func(a, b Answer) bool { return a.Option == b.Option && a.Value == b.Value })
	})
}

// personalized は、文字を入れた商品を含むかを返す。ほかの人に売れないので、お客さまの都合では返品できない。
func (l Line) personalized() bool {
	return slices.ContainsFunc(l.Customizations, func(c Customization) bool {
		return slices.ContainsFunc(c.Answers, func(a Answer) bool { return a.Text })
	})
}
