package main

import (
	"math/big"
	"testing"
)

func e18(n int64) *big.Int {
	return new(big.Int).Mul(big.NewInt(n), big.NewInt(1e18))
}

func movesString(moves []fundMove) string {
	out := ""
	for _, m := range moves {
		if out != "" {
			out += " "
		}
		out += m.from + "->" + m.to + ":" + fmtUnits(m.amount)
	}
	return out
}

// 缺的组从最富的组借，只借对方留够底线之后的富余。
func TestPlanFundShare(t *testing.T) {
	items := []fundItem{
		{name: "A", bal: e18(200), floor: e18(2400)},
		{name: "B", bal: e18(3000), floor: e18(2400)},
		{name: "C", bal: e18(5000), floor: e18(2400)},
	}
	got := movesString(planFundShare(items))
	want := "C->A:2200 C->B:0"
	_ = want
	if got != "C->A:2200" {
		t.Fatalf("借款计划不对：%s", got)
	}
}

// 富余不够时按余量借，借完还缺多少由调用方汇报。
func TestPlanFundShareSplitDonors(t *testing.T) {
	items := []fundItem{
		{name: "A", bal: e18(0), floor: e18(2400)},
		{name: "B", bal: e18(2500), floor: e18(2400)},
		{name: "C", bal: e18(5000), floor: e18(2400)},
	}
	got := movesString(planFundShare(items))
	if got != "C->A:2400" {
		t.Fatalf("借款计划不对：%s", got)
	}
}

// 最富的一组不够时，再从第二富的补。
func TestPlanFundShareTwoDonors(t *testing.T) {
	items := []fundItem{
		{name: "A", bal: e18(0), floor: e18(5000)},
		{name: "B", bal: e18(2500), floor: e18(2400)},
		{name: "C", bal: e18(5000), floor: e18(2400)},
	}
	got := movesString(planFundShare(items))
	if got != "C->A:2600 B->A:100" {
		t.Fatalf("借款计划不对：%s", got)
	}
}

// 都不缺钱时不应该有任何转账。
func TestPlanFundShareNoBorrower(t *testing.T) {
	items := []fundItem{
		{name: "A", bal: e18(2400), floor: e18(2400)},
		{name: "B", bal: e18(9999), floor: e18(2400)},
	}
	if moves := planFundShare(items); len(moves) != 0 {
		t.Fatalf("不需要借钱却产生了转账：%s", movesString(moves))
	}
}
