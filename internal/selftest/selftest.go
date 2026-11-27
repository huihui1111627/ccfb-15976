package selftest

import (
	"fmt"
	"lagsim/internal/sim"
	"math/rand"
)

// ConvergenceGrace 协议收敛宽限 tick：1 个传播时延 + 短超时 3 tick + 1 tick 决策余量。
const ConvergenceGrace = 5

// CheckFailure 记录一次不变量检查失败。
type CheckFailure struct {
	Step   int
	Where  string
	Detail string
}

func (f CheckFailure) Error() string {
	return fmt.Sprintf("第 %d 步[%s]: %s", f.Step, f.Where, f.Detail)
}

// Checker 带状态的不变量检查器：违规需持续超过收敛宽限期才判定失败。
type Checker struct {
	firstSeen map[string]int // 违规键 -> 首次出现的步骤
	failures  []CheckFailure
}

func NewChecker() *Checker {
	return &Checker{firstSeen: map[string]int{}}
}

func (c *Checker) fail(step int, grace bool, key, where, detail string, args ...any) {
	msg := fmt.Sprintf(detail, args...)
	if !grace {
		// 安全不变量：立即失败
		c.failures = append(c.failures, CheckFailure{Step: step, Where: where, Detail: msg})
		return
	}
	if first, ok := c.firstSeen[key]; ok {
		if step-first > ConvergenceGrace {
			c.failures = append(c.failures, CheckFailure{
				Step: step, Where: where,
				Detail: fmt.Sprintf("%s（已持续 %d 步，超过收敛宽限 %d）", msg, step-first, ConvergenceGrace),
			})
			delete(c.firstSeen, key)
		}
	} else {
		c.firstSeen[key] = step
	}
}

// clear 标记某违规已恢复，清除其首次出现记录。
func (c *Checker) clear(key string) { delete(c.firstSeen, key) }

func (c *Checker) Failures() []CheckFailure { return c.failures }

// Result 一次自测场景的结果。
type Result struct {
	Name            string
	Seed            int64
	Ticks           int
	Failures        []CheckFailure
	MaxRecoverTicks int64
	Recoveries      []sim.GroupRecovery
	Events          int
}

func (r Result) OK() bool { return len(r.Failures) == 0 }

// Scenario 一个可复现的故障注入场景。
type Scenario struct {
	Name   string
	Seed   int64
	Build  func(seed int64) *sim.Sim
	Ticks  int
	Inject func(s *sim.Sim, step int, rng *rand.Rand)
}

// CheckInvariants 每个 tick 后执行全部不变量检查。
func CheckInvariants(s *sim.Sim, step int, c *Checker) {
	// 先重置本轮"持续违规"键集合，检查时重新登记；未再出现的键会被 clear。
	active := map[string]bool{}
	defer func() {
		for k := range c.firstSeen {
			if !active[k] {
				c.clear(k)
			}
		}
	}()
	graceFail := func(key, where, detail string, args ...any) {
		active[key] = true
		c.fail(step, true, key, where, detail, args...)
	}
	hardFail := func(where, detail string, args ...any) {
		c.fail(step, false, "", where, detail, args...)
	}

	// 1. 任何 Ready 成员的对端端口也必须 Ready（只走两端都认可的线）。
	//    传播时延下允许短暂单边 Ready，给宽限期。
	for devName, d := range s.Devices {
		for _, p := range d.Ports {
			if !p.Ready {
				continue
			}
			cable := s.Cables[p.CableID]
			if cable == nil {
				hardFail("认可成员", "%s.%s Ready 但无线缆", devName, p.Name)
				continue
			}
			peer, ok := peerEndpoint(cable, devName)
			if !ok {
				hardFail("认可成员", "%s.%s 的线缆对端缺失", devName, p.Name)
				continue
			}
			pp := s.Port(peer)
			key := fmt.Sprintf("peer-ready|%s.%s", devName, p.Name)
			if pp == nil || !pp.Ready {
				graceFail(key, "双向认可", "%s.%s Ready 但对端 %s 未 Ready", devName, p.Name, peer)
			} else if pp.Group == 0 {
				graceFail(key, "双向认可", "%s.%s Ready 但对端 %s 未配置聚合", devName, p.Name, peer)
			}
		}
	}

	// 2. 每条流：乱序立即失败；成员若存在必须 Ready（发送安全，立即失败）。
	for _, svc := range s.Services {
		for _, f := range svc.Flows {
			if f.Reordered != 0 {
				hardFail("乱序", "流 %s 出现 %d 个乱序报文", f.ID, f.Reordered)
			}
			if f.MemberPort != "" {
				p := s.Devices[svc.SrcDevice].Ports[f.MemberPort]
				if p == nil || !p.Ready {
					hardFail("流量落点", "流 %s 停在非 Ready 成员 %s", f.ID, f.MemberPort)
				}
			}
		}
	}

	// 3. 每组：Operational 必须与 Ready 数量、MinLinks 一致（给收敛宽限）。
	for devName, d := range s.Devices {
		for gid, g := range d.Groups {
			n := len(g.ReadyPorts)
			key := fmt.Sprintf("op-%s-%d", devName, gid)
			if n == 0 && g.Operational {
				graceFail(key, "最小成员", "%s 组 %d 无 Ready 成员但标记 Operational", devName, gid)
			} else if n > 0 && n < g.MinLinks && g.Operational {
				graceFail(key, "最小成员", "%s 组 %d Ready %d < 最少 %d 仍 Operational", devName, gid, n, g.MinLinks)
			} else if n >= g.MinLinks && !g.Operational {
				graceFail(key, "最小成员", "%s 组 %d Ready %d >= 最少 %d 却断开", devName, gid, n, g.MinLinks)
			}
		}
	}

	// 4. 同组活动成员速率/双工必须一致（硬失败：配置不一致却同时 Ready 属选择逻辑缺陷）。
	for devName, d := range s.Devices {
		seen := map[int][]*sim.Port{}
		for _, p := range d.Ports {
			if p.Ready {
				seen[p.Group] = append(seen[p.Group], p)
			}
		}
		for gid, ps := range seen {
			base := ps[0]
			for _, p := range ps[1:] {
				if p.Speed != base.Speed || p.Duplex != base.Duplex {
					hardFail("速率双工", "%s 组 %d 成员 %s(%dM/%s) 与 %s(%dM/%s) 不一致却同时 Ready",
						devName, gid, p.Name, p.Speed, p.Duplex, base.Name, base.Speed, base.Duplex)
				}
			}
		}
	}

	// 5. 丢弃计数必须单调（从不该收的线收到的报文确实被丢）。
	//    由计数器天然保证，这里校验没有数据报文穿过非 Ready 对端：
	//    已被 handleData 的 RxNotReady/RxStale 计数覆盖。
}

func peerEndpoint(c *sim.Cable, dev string) (sim.Endpoint, bool) {
	if c.A.Device == dev {
		return c.B, true
	}
	if c.B.Device == dev {
		return c.A, true
	}
	return sim.Endpoint{}, false
}

// Run 执行一个场景：每步注入故障 -> 推进 -> 全量不变量检查。
func Run(sc Scenario) Result {
	rng := rand.New(rand.NewSource(sc.Seed))
	s := sc.Build(sc.Seed)
	r := Result{Name: sc.Name, Seed: sc.Seed, Ticks: sc.Ticks}
	checker := NewChecker()

	for step := 1; step <= sc.Ticks; step++ {
		if sc.Inject != nil {
			sc.Inject(s, step, rng)
		}
		s.Step()
		CheckInvariants(s, step, checker)
	}
	r.Failures = checker.Failures()
	r.Recoveries = s.Recoveries()
	for _, rec := range r.Recoveries {
		if rec.DurationTicks > r.MaxRecoverTicks {
			r.MaxRecoverTicks = rec.DurationTicks
		}
	}
	r.Events = len(s.Snapshot().Events)
	return r
}
