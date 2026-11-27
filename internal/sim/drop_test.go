package sim

import "testing"

// 需求 4：到达非 Ready 成员端口的数据报文必须被丢弃并计数。
func TestDropOnNotReady(t *testing.T) {
	s := BuildDemo(11)
	for i := 0; i < 10; i++ {
		s.Step()
	}
	// Gi1/0/3 是热备（STANDBY，非 Ready）。直接往它的线缆里注入一个数据报文。
	p := s.Devices["D1-中控室"].Ports["Gi1/0/3"]
	if p.Ready {
		t.Fatal("Gi1/0/3 应为热备而非 Ready")
	}
	c := s.Cables[p.CableID]
	// 从 D2 侧发往 D1 的 Gi1/0/3
	c.qBA = append(c.qBA, &Packet{
		Kind: PktData, From: Endpoint{"D2-晒盐场", "Gi2/0/3"}, To: Endpoint{"D1-中控室", "Gi1/0/3"},
		FlowID: "inject-x", Seq: 1, Epoch: 1, GroupID: 100,
	})
	before := p.Counters.RxNotReady
	s.Step()
	if p.Counters.RxNotReady != before+1 {
		t.Fatalf("非 Ready 端口应收下并丢弃报文，RxNotReady before=%d after=%d", before, p.Counters.RxNotReady)
	}
	if p.Counters.DataRx != 0 {
		t.Fatalf("被丢弃的报文不应计入 DataRx，实际 %d", p.Counters.DataRx)
	}
}

// 需求 4：旧纪元残留报文丢弃（防成员切换后的乱序/重复）。
func TestDropStaleEpoch(t *testing.T) {
	s := BuildDemo(12)
	for i := 0; i < 10; i++ {
		s.Step()
	}
	p := s.Devices["D1-中控室"].Ports["Gi1/0/1"]
	if !p.Ready {
		t.Fatal("Gi1/0/1 应 Ready")
	}
	c := s.Cables[p.CableID]
	goodEpoch := p.ReadyEpoch
	c.qBA = append(c.qBA, &Packet{
		Kind: PktData, From: Endpoint{"D2-晒盐场", "Gi2/0/1"}, To: Endpoint{"D1-中控室", "Gi1/0/1"},
		FlowID: "inject-stale", Seq: 1, Epoch: goodEpoch - 1, GroupID: 100,
	})
	before := p.Counters.RxStale
	s.Step()
	if p.Counters.RxStale != before+1 {
		t.Fatalf("旧纪元报文应被丢弃计数，RxStale before=%d after=%d", before, p.Counters.RxStale)
	}
}

// 每根线独立统计：错误只计入故障线。
func TestPerCableCounters(t *testing.T) {
	s := BuildDemo(13)
	for i := 0; i < 10; i++ {
		s.Step()
	}
	_ = s.SetCableErrRate("F2", 1.0) // 100% 误码
	for i := 0; i < 12; i++ {
		s.Step()
	}
	bad := s.Devices["D1-中控室"].Ports["Gi1/0/2"]
	good := s.Devices["D1-中控室"].Ports["Gi1/0/1"]
	if bad.Counters.RxError+bad.Counters.TxError == 0 {
		t.Fatal("F2 应累计错误")
	}
	if good.Counters.RxError != 0 || good.Counters.TxError != 0 {
		t.Fatalf("F1 不应有错误，rx=%d tx=%d", good.Counters.RxError, good.Counters.TxError)
	}
}
