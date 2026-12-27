package domain

// TaxRates は、1万分の1単位の税率。変わるときは、注文した日で選べるようにする。
var TaxRates = map[TaxCategory]int64{TaxStandard: 1000, TaxReduced: 800}

// Tax は、税率ごとの内訳。
type Tax struct {
	Category TaxCategory `json:"category"`
	RateBps  int64       `json:"rate_bps"`
	Taxable  int64       `json:"taxable"` // 税込み
	Amount   int64       `json:"amount"`
}

// taxesOf は店舗別注文の消費税を計算する。端数は税率ごとに1回だけ切り捨てる。
// 送料は標準税率に含める。
func taxesOf(lines []Line, shippingFee int64) []Tax {
	taxable := map[TaxCategory]int64{TaxStandard: shippingFee}
	for _, l := range lines {
		taxable[l.Tax] += l.Amount()
	}
	var res []Tax
	for _, c := range []TaxCategory{TaxStandard, TaxReduced} {
		if n := taxable[c]; n > 0 {
			res = append(res, Tax{Category: c, RateBps: TaxRates[c], Taxable: n, Amount: n * TaxRates[c] / (10000 + TaxRates[c])})
		}
	}
	return res
}
