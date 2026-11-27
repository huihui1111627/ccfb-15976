package selftest

import (
	"fmt"
	"lagsim/internal/sim"
	"math/rand"
)

const demoCables = 4

// S1 随机断线：固定种子，在不同步骤随机断开/恢复 F1~F4。
func S1() Scenario {
	return Scenario{
		Name:  "S1-随机断线重连",
		Seed:  20261128,
		Ticks: 120,
		Build: sim.BuildDemo,
		Inject: func(s *sim.Sim, step int, rng *rand.Rand) {
			if step <= 8 || step%6 != 0 {
				return
			}
			id := fmt.Sprintf("F%d", rng.Intn(demoCables)+1)
			c := s.Cables[id]
			// 70% 概率断开，30% 概率恢复
			if c.Up && rng.Float64() < 0.7 {
				_ = s.SetCableUp(id, false)
			} else if !c.Up {
				_ = s.SetCableUp(id, true)
			}
		},
	}
}

// S2 一端没配聚合：中途把 D2 的成员端口逐个移出聚合组，再恢复。
func S2() Scenario {
	return Scenario{
		Name:  "S2-一端未配聚合",
		Seed:  20261129,
		Ticks: 120,
		Build: sim.BuildDemo,
		Inject: func(s *sim.Sim, step int, rng *rand.Rand) {
			d2Ports := []string{"Gi2/0/1", "Gi2/0/2", "Gi2/0/3", "Gi2/0/4"}
			switch {
			case step == 20:
				_ = s.SetPortGroup("D2-晒盐场", "Gi2/0/1", 0)
			case step == 30:
				_ = s.SetPortGroup("D2-晒盐场", "Gi2/0/2", 0)
			case step == 55:
				_ = s.SetPortGroup("D2-晒盐场", "Gi2/0/1", 100)
			case step == 65:
				_ = s.SetPortGroup("D2-晒盐场", "Gi2/0/2", 100)
			case step == 80 && rng.Float64() < 1.0:
				// 随机关一个再开
				_ = s.SetPortEnabled("D1-中控室", "Gi1/0/3", false)
			case step == 95:
				_ = s.SetPortEnabled("D1-中控室", "Gi1/0/3", true)
			case step == 100:
				_ = d2Ports // 保留端口名引用，便于扩展
			}
		},
	}
}

// S3 接错线：把光纤改接到 D3-隔壁柜，再改回来。
func S3() Scenario {
	return Scenario{
		Name:  "S3-接错设备",
		Seed:  20261130,
		Ticks: 120,
		Build: sim.BuildDemo,
		Inject: func(s *sim.Sim, step int, rng *rand.Rand) {
			switch step {
			case 18:
				// F2 的 D2 端从 Gi2/0/2 改接到 D3 的 Gi3/0/1
				_ = s.Rewire("F2", "b", sim.Endpoint{Device: "D3-隔壁柜", Port: "Gi3/0/1"})
			case 50:
				// 再改错一根：F3 的 D1 端改接到 D3（D3 没有对应端口接回，仅制造单边错接）
				_ = s.Rewire("F3", "a", sim.Endpoint{Device: "D3-隔壁柜", Port: "Gi3/0/9"})
			case 80:
				// 恢复正确接线
				_ = s.Rewire("F2", "b", sim.Endpoint{Device: "D2-晒盐场", Port: "Gi2/0/2"})
				_ = s.Rewire("F3", "a", sim.Endpoint{Device: "D1-中控室", Port: "Gi1/0/3"})
			}
		},
	}
}

// S4 速率/双工不一致 + 热备提升 + 高误码自动退出 + 大量流量。
func S4() Scenario {
	return Scenario{
		Name:  "S4-速率双工-热备-误码",
		Seed:  20261201,
		Ticks: 150,
		Build: func(seed int64) *sim.Sim {
			s := sim.BuildDemo(seed)
			// 大流量：每流每 tick 8 个报文
			for _, svc := range s.Services {
				svc.RatePerFlow = 8
			}
			return s
		},
		Inject: func(s *sim.Sim, step int, rng *rand.Rand) {
			switch step {
			case 20:
				// Gi1/0/1 改成 100M/half，与对端 1000M/full 不一致，必须被挡
				_ = s.SetPortSpeedDuplex("D1-中控室", "Gi1/0/1", 100, "half")
			case 45:
				// 恢复，热备成员应提升为 Active
				_ = s.SetPortSpeedDuplex("D1-中控室", "Gi1/0/1", 1000, "full")
			case 60:
				// F2 高误码：持续出错，ErrRetireN 次后自动退出，F3/F4 热备补位
				_ = s.SetCableErrRate("F2", 0.6)
			case 95:
				// 误码消除，冷却后允许重新加入
				_ = s.SetCableErrRate("F2", 0)
			case 110:
				// 调整 Active 上限为 3，验证热备转活动
				s.SetGroupConfig("D1-中控室", 100, 2, 3)
				s.SetGroupConfig("D2-晒盐场", 100, 2, 3)
			case 125:
				// 最小成员数临时调到 4（当前只有 3~4 根可用），验证整组断开与备用路径
				s.SetGroupConfig("D1-中控室", 100, 4, 3)
				s.SetGroupConfig("D2-晒盐场", 100, 4, 3)
			case 140:
				s.SetGroupConfig("D1-中控室", 100, 2, 3)
				s.SetGroupConfig("D2-晒盐场", 100, 2, 3)
			}
		},
	}
}

func All() []Scenario {
	return []Scenario{S1(), S2(), S3(), S4()}
}
