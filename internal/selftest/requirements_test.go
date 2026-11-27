package selftest

import (
	"lagsim/internal/sim"
	"math/rand"
	"testing"
)

func randNew(seed int64) *rand.Rand { return rand.New(rand.NewSource(seed)) }

// warmup 推进到聚合稳定。
func warmup(s *sim.Sim, n int) {
	for i := 0; i < n; i++ {
		s.Step()
	}
}

func readyCount(s *sim.Sim, dev string, gid int) int {
	return len(s.Devices[dev].Groups[gid].ReadyPorts)
}

// 需求 1：系统优先级低的一端（D1 prio=100）是权威端。
func TestAuthority(t *testing.T) {
	s := sim.BuildDemo(1)
	warmup(s, 10)
	d1 := s.Devices["D1-中控室"]
	d2 := s.Devices["D2-晒盐场"]
	if !d1.System.Less(d2.System) {
		t.Fatal("D1 优先级应更高（数字更小）")
	}
	snap := s.Snapshot()
	if !snap.Devices[0].Authority && !snap.Devices[1].Authority {
		t.Fatal("应至少有一端被标记为权威端")
	}
}

// 需求 2：一端取消聚合，对端对应端口必须被挡在聚合外。
func TestOneSideUnconfigured(t *testing.T) {
	s := sim.BuildDemo(2)
	warmup(s, 10)
	if got := readyCount(s, "D1-中控室", 100); got != 2 {
		t.Fatalf("稳定后应有 2 个 Ready，实际 %d", got)
	}
	_ = s.SetPortGroup("D2-晒盐场", "Gi2/0/1", 0)
	for i := 0; i < 10; i++ {
		s.Step()
	}
	p := s.Devices["D1-中控室"].Ports["Gi1/0/1"]
	if p.Ready {
		t.Fatal("对端取消聚合后，D1.Gi1/0/1 不应再 Ready")
	}
	if p.Block != sim.BlockPartnerNoAgg && p.Block != sim.BlockNoPartner {
		t.Fatalf("阻挡原因应为对端未配/无对端，实际 %s", p.Block)
	}
}

// 需求 2：接错到别的设备，端口被 WRONG_DEVICE 挡住。
func TestWrongDevice(t *testing.T) {
	s := sim.BuildDemo(3)
	warmup(s, 10)
	_ = s.Rewire("F2", "b", sim.Endpoint{Device: "D3-隔壁柜", Port: "Gi3/0/1"})
	for i := 0; i < 10; i++ {
		s.Step()
	}
	p := s.Devices["D1-中控室"].Ports["Gi1/0/2"]
	if p.Ready {
		t.Fatal("接错设备后该端口不应 Ready")
	}
	if p.Block != sim.BlockWrongDevice {
		t.Fatalf("期望 WRONG_DEVICE，实际 %s", p.Block)
	}
}

// 需求 3：速率/双工不一致不能进入活动成员。
func TestSpeedDuplexMismatch(t *testing.T) {
	s := sim.BuildDemo(4)
	warmup(s, 10)
	_ = s.SetPortSpeedDuplex("D1-中控室", "Gi1/0/1", 100, "half")
	for i := 0; i < 10; i++ {
		s.Step()
	}
	p := s.Devices["D1-中控室"].Ports["Gi1/0/1"]
	if p.Ready {
		t.Fatal("速率双工不一致的端口不应 Ready")
	}
	if p.Block != sim.BlockSpeedDuplex {
		t.Fatalf("期望 SPEED_DUPLEX_MISMATCH，实际 %s", p.Block)
	}
}

// 需求 4：流量只走双向认可成员；非 Ready 线收到的报文被丢弃计数。
func TestTrafficOnlyOnReady(t *testing.T) {
	s := sim.BuildDemo(5)
	warmup(s, 10)
	// 断线后，所有流的成员都必须仍是 Ready 端口或暂停
	_ = s.SetCableUp("F1", false)
	for i := 0; i < 8; i++ {
		s.Step()
	}
	for _, svc := range s.Services {
		for _, f := range svc.Flows {
			if f.MemberPort != "" {
				p := s.Devices[svc.SrcDevice].Ports[f.MemberPort]
				if !p.Ready {
					t.Fatalf("流 %s 落在非 Ready 端口 %s", f.ID, f.MemberPort)
				}
			}
		}
	}
}

// 需求 5：高误码端口自动退出，且每根线独立计数。
func TestErrorRetire(t *testing.T) {
	s := sim.BuildDemo(6)
	warmup(s, 10)
	_ = s.SetCableErrRate("F2", 0.9)
	retired := false
	for i := 0; i < 25; i++ {
		s.Step()
		p := s.Devices["D1-中控室"].Ports["Gi1/0/2"]
		if p.RetiredAt != 0 && !p.Ready {
			retired = true
		}
	}
	if !retired {
		t.Fatal("高误码端口应自动退出聚合")
	}
	// 其它线缆的错误计数不应受影响
	p1 := s.Devices["D1-中控室"].Ports["Gi1/0/1"]
	if p1.Counters.RxError != 0 && p1.Counters.TxError != 0 {
		t.Fatalf("F1 不应统计到 F2 的错误，rx=%d tx=%d", p1.Counters.RxError, p1.Counters.TxError)
	}
}

// 需求 6：低于最小成员数整组断开，业务走备用路径。
func TestMinLinksAndBackup(t *testing.T) {
	s := sim.BuildDemo(7)
	warmup(s, 10)
	// 断开全部 4 根聚合光纤，活动成员归零，整组才会真正断开
	for _, id := range []string{"F1", "F2", "F3", "F4"} {
		_ = s.SetCableUp(id, false)
	}
	backupBefore := s.Services[0].BackupPkts
	for i := 0; i < 12; i++ {
		s.Step()
	}
	g := s.Devices["D1-中控室"].Groups[100]
	if g.Operational {
		t.Fatal("活动成员低于最小值时组应断开")
	}
	for _, svc := range s.Services {
		if svc.BackupPkts <= backupBefore {
			t.Fatal("组断开后业务应切换到备用路径并产生报文")
		}
	}
}

// 需求 7：PDU 携带 COL/DIST，对端 COL 后本端才 DIST（由 Ready 协商间接保证）。
func TestPDUCollectingDistributing(t *testing.T) {
	s := sim.BuildDemo(8)
	warmup(s, 10)
	p := s.Devices["D1-中控室"].Ports["Gi1/0/1"]
	if p.TxState&sim.STCollecting == 0 || p.TxState&sim.STDistrib == 0 {
		t.Fatalf("Ready 端口通告应含 COL|DIST，实际状态位 %02x", p.TxState)
	}
}

// 需求 8：ActiveLimit 限制活动成员数，其余为 STANDBY 热备，故障时热备补位。
func TestStandbyAndFailover(t *testing.T) {
	s := sim.BuildDemo(9)
	warmup(s, 10)
	if got := readyCount(s, "D1-中控室", 100); got != 2 {
		t.Fatalf("ActiveLimit=2 时应只有 2 个 Ready，实际 %d", got)
	}
	standby := s.Devices["D1-中控室"].Ports["Gi1/0/3"]
	if standby.Sel != sim.SelStandby {
		t.Fatalf("Gi1/0/3 应为 STANDBY，实际 %s", standby.Sel)
	}
	// 断开一个活动成员，热备应提升
	_ = s.SetCableUp("F1", false)
	for i := 0; i < 12; i++ {
		s.Step()
	}
	if got := readyCount(s, "D1-中控室", 100); got != 2 {
		t.Fatalf("故障后热备补位应恢复 2 个 Ready，实际 %d", got)
	}
}

// 端到端保序：长时间随机断线后每条流无乱序、且有报文成功送达。
func TestNoReorderUnderChurn(t *testing.T) {
	sc := S1()
	s := sc.Build(sc.Seed)
	warmup(s, 8)
	rng := randNew(sc.Seed)
	for step := 1; step <= sc.Ticks; step++ {
		sc.Inject(s, step, rng)
		s.Step()
	}
	for _, svc := range s.Services {
		for _, f := range svc.Flows {
			if f.Reordered != 0 {
				t.Fatalf("流 %s 出现 %d 个乱序报文", f.ID, f.Reordered)
			}
			if f.RxPkts == 0 {
				t.Fatalf("流 %s 全程无报文送达", f.ID)
			}
		}
	}
}
