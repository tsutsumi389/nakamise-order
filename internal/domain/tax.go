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

// taxesOf は、税区分ごとの税込みの額から消費税を計算する。端数は税率ごとに1回だけ切り捨てる。
// 額は、店舗が負担する値引きを引き、標準税率に送料を含めたもの。モールが負担する値引きとポイントは引かない。
func taxesOf(taxable map[TaxCategory]int64) []Tax {
	var res []Tax
	for _, c := range []TaxCategory{TaxStandard, TaxReduced} {
		if n := taxable[c]; n > 0 {
			res = append(res, Tax{Category: c, RateBps: TaxRates[c], Taxable: n, Amount: n * TaxRates[c] / (10000 + TaxRates[c])})
		}
	}
	return res
}
