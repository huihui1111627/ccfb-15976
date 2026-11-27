package sim

import (
	"fmt"
	"sort"
)

// 新增阻挡原因：非权威端听从权威端决策。
const BlockDeferPartner BlockReason = "PARTNER_NOT_SELECTED"

func (b BlockReason) label2() string {
	if b == BlockDeferPartner {
		return "权威端未选中该链路，本端听从裁决"
	}
	return b.Label()
}

// Step 推进一个仿真秒。顺序：交付在途报文 -> LACP 决策 -> 业务流量 -> 发送新通告。
func (s *Sim) Step() {
	if s.Paused {
		return
	}
	s.Tick++
	tick := s.Tick

	s.deliver(tick)

	names := make([]string, 0, len(s.Devices))
	for n := range s.Devices {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		s.runLACP(s.Devices[n], tick)
	}
	if s.AutoTraffic {
		s.runTraffic(tick)
	}
	for _, n := range names {
		s.sendLACPDUs(s.Devices[n], tick)
	}
}

// ---------------- 报文交付 ----------------

func (s *Sim) deliver(tick int64) {
	ids := make([]string, 0, len(s.Cables))
	for id := range s.Cables {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		c := s.Cables[id]
		if !c.Up {
			continue
		}
		// A->B
		left := c.qAB
		c.qAB = nil
		for _, pkt := range left {
			s.deliverOne(c, pkt, c.B, tick)
		}
		// B->A
		left = c.qBA
		c.qBA = nil
		for _, pkt := range left {
			s.deliverOne(c, pkt, c.A, tick)
		}
	}
}

func (s *Sim) deliverOne(c *Cable, pkt *Packet, dst Endpoint, tick int64) {
	// 线缆误码：按固定种子随机判定
	if c.ErrRate > 0 && s.Rand.Float64() < c.ErrRate {
		if p := s.Port(dst); p != nil {
			p.Counters.RxError++
			s.noteError(p, tick)
		}
		return
	}
	switch pkt.Kind {
	case PktLACP:
		s.handleLACP(pkt, tick)
	case PktData:
		s.handleData(pkt, tick)
	}
}

func (s *Sim) handleLACP(pkt *Packet, tick int64) {
	p := s.Port(pkt.To)
	if p == nil || !p.Enabled || p.Group == 0 {
		if p != nil {
			p.Counters.RxLACPBlocked++
		}
		return
	}
	l := pkt.LACP
	p.Counters.LACPRx++
	prevState := byte(0)
	hadPartner := p.Partner != nil
	if p.Partner != nil {
		prevState = p.Partner.State
	}
	p.Partner = &PartnerInfo{
		System:   l.System,
		Key:      l.Key,
		Port:     l.Port,
		Prio:     l.PortPrio,
		Speed:    l.Speed,
		Duplex:   l.Duplex,
		State:    l.State,
		LastSeen: tick,
	}
	p.LastPDU = tick
	if p.Timeout {
		p.Timeout = false
		s.log(Event{Code: "pdu_recover", Device: pkt.To.Device, Port: pkt.To.Port, Group: p.Group,
			Detail: fmt.Sprintf("%s.%s 重新收到对端通告", pkt.To.Device, pkt.To.Port)})
	}
	if !hadPartner || prevState != l.State {
		s.log(Event{Code: "pdu_learn", Device: pkt.To.Device, Port: pkt.To.Port, Group: p.Group,
			Detail: fmt.Sprintf("%s.%s 收到 %s 的通告 key=%d 状态=[%s]",
				pkt.To.Device, pkt.To.Port, l.System, l.Key, stateString(l.State))})
	}
}

// rxSeqs 记录每个接收端每条流的最后序号，用于乱序检测。
func (s *Sim) flowRecvKey(dstDev, flowID string) string { return dstDev + "|" + flowID }

func (s *Sim) handleData(pkt *Packet, tick int64) {
	dst := pkt.To
	p := s.Port(dst)
	if p == nil || !p.Enabled {
		// 接到了不存在/停用的端口
		if p != nil {
			p.Counters.RxWrongPort++
		}
		s.log(Event{Code: "drop_wrongport", Device: dst.Device, Port: dst.Port, Group: pkt.GroupID,
			Detail: fmt.Sprintf("流 %s 报文到达无效端口 %s，丢弃", pkt.FlowID, dst)})
		return
	}
	if p.Group == 0 {
		// 未配聚合的端口：仅接受备用路径/直连流量
		p.Counters.DataRx++
		return
	}
	if !p.Ready {
		// 需求 4：从不该收的线上收到的报文丢掉并计数
		p.Counters.RxNotReady++
		s.log(Event{Code: "drop_notready", Device: dst.Device, Port: dst.Port, Group: pkt.GroupID,
			Detail: fmt.Sprintf("流 %s 报文到达未就绪成员 %s.%s(%s)，丢弃",
				pkt.FlowID, dst.Device, dst.Port, p.Block.label2())})
		return
	}
	if pkt.Epoch != p.ReadyEpoch {
		// 旧纪元残留：丢弃，杜绝成员切换后的乱序/重复
		p.Counters.RxStale++
		return
	}
	// 乱序检测
	key := s.flowRecvKey(dst.Device, pkt.FlowID)
	if last, ok := s.rxSeqs[key]; ok && pkt.Seq <= last {
		p.Counters.DataRx++ // 仍是收到的报文，但计数乱序
		if f := s.flows[pkt.FlowID]; f != nil {
			f.Reordered++
		}
		return
	}
	s.rxSeqs[key] = pkt.Seq
	p.Counters.DataRx++
	if f := s.flows[pkt.FlowID]; f != nil {
		f.RxPkts++
	}
}

// ---------------- LACP 决策 ----------------

type portEval struct {
	p       *Port
	reason  BlockReason
	eligible bool
}

func (s *Sim) runLACP(d *Device, tick int64) {
	// 先处理不属于任何聚合组（或停用）的端口：其 LACP 运行状态必须回到初始值，
	// 否则"一端取消聚合"后旧的 SELECTED/ATTACHED/Ready 会残留。
	for _, p := range d.SortedPorts() {
		if p.Group == 0 || !p.Enabled {
			s.resetPortState(p, d, tick)
			continue
		}
	}
	gids := make([]int, 0, len(d.Groups))
	for g := range d.Groups {
		gids = append(gids, g)
	}
	sort.Ints(gids)
	for _, gid := range gids {
		s.evalGroup(d, d.Groups[gid], tick)
	}
}

// resetPortState 把端口的 LACP 选择/MUX/Partner/Ready 全部复位。
func (s *Sim) resetPortState(p *Port, d *Device, tick int64) {
	wasReady := p.Ready
	if p.Sel != SelUnselected || p.Mux != MuxDetached || p.Block != BlockNone || p.Partner != nil {
		p.Sel = SelUnselected
		p.Mux = MuxDetached
		p.Block = BlockNoPartner
		p.Partner = nil
		p.Timeout = false
		p.SinceTick = tick
	}
	p.Ready = false
	if wasReady {
		p.ReadyEpoch++
		s.log(Event{Code: "member_exit", Device: d.Name, Port: p.Name, Group: p.Group,
			Detail: fmt.Sprintf("%s.%s 离开聚合配置，活动成员复位", d.Name, p.Name)})
	}
}

func (s *Sim) evalGroup(d *Device, g *Group, tick int64) {
	gid := g.ID
	ports := s.groupPorts(d, gid)

	// 参考速率/双工：组内优先级最高（数字最小）的使能端口为准
	var refSpeed int
	var refDuplex string
	for _, p := range ports {
		if p.Enabled {
			refSpeed, refDuplex = p.Speed, p.Duplex
			break
		}
	}

	evals := make([]*portEval, 0, len(ports))
	for _, p := range ports {
		ev := &portEval{p: p}
		evals = append(evals, ev)
		if !p.Enabled {
			ev.reason = BlockNoPartner
			continue
		}
		// 错误过多自动退出后的冷却
		s.trimErrWindow(p, tick)
		if p.RetiredAt != 0 {
			if tick-p.RetiredAt >= Cooldown {
				p.RetiredAt = 0
				p.ErrTicks = nil
				s.log(Event{Code: "member_retry", Device: d.Name, Port: p.Name, Group: gid,
					Detail: fmt.Sprintf("%s.%s 冷却结束，尝试重新加入聚合", d.Name, p.Name)})
			} else {
				ev.reason = BlockErrorRetired
				continue
			}
		}
		cable := s.cableOf(p)
		if cable == nil || !cable.Up {
			ev.reason = BlockCableDown
			continue
		}
		// 超时检查
		if p.Partner != nil {
			to := int64(ShortTo)
			if !d.ShortTO {
				to = LongTo
			}
			if tick-p.LastPDU > to {
				if !p.Timeout {
					p.Timeout = true
					// 清空陈旧对端信息，避免基于过期 SYNC/COL 维持附着
					p.Partner = nil
					s.log(Event{Code: "pdu_timeout", Device: d.Name, Port: p.Name, Group: gid,
						Detail: fmt.Sprintf("%s.%s 连续 %d tick 未收到对端通告，判定失效并清除对端信息", d.Name, p.Name, to)})
				}
			}
		}
		if p.Partner == nil || p.Timeout {
			ev.reason = BlockNoPartner
			continue
		}
		// 需求 2：接错到别的设备
		if p.ExpPeerMAC != "" && p.Partner.System.MAC != p.ExpPeerMAC {
			ev.reason = BlockWrongDevice
			continue
		}
		// 需求 2：对端没配聚合（PDU 中 AGG 位为 0 / key=0）
		if p.Partner.Key == 0 || p.Partner.State&STAgg == 0 {
			ev.reason = BlockPartnerNoAgg
			continue
		}
		// 需求 3：速率/双工不一致（与对端、与组参考都要一致）
		if p.Partner.Speed != p.Speed || p.Partner.Duplex != p.Duplex ||
			(refSpeed != 0 && (p.Speed != refSpeed || p.Duplex != refDuplex)) {
			ev.reason = BlockSpeedDuplex
			continue
		}
		ev.eligible = true
	}

	// 需求 2 延伸：同组端口对端必须是同一台系统，否则异类标 DifferentSystem
	var firstSys *SystemID
	for _, ev := range evals {
		if !ev.eligible {
			continue
		}
		if firstSys == nil {
			sys := ev.p.Partner.System
			firstSys = &sys
			continue
		}
		if ev.p.Partner.System != *firstSys {
			ev.eligible = false
			ev.reason = BlockDifferentSystem
		}
	}

	// 需求 1：谁是权威端（系统优先级小，MAC 兜底）
	authority := true
	var partnerSys SystemID
	if firstSys != nil {
		partnerSys = *firstSys
		authority = d.System.Less(partnerSys)
	}

	// 选择：合格端口先全部候选，再按 ActiveLimit 截热备
	var candidates []*portEval
	for _, ev := range evals {
		if ev.eligible {
			candidates = append(candidates, ev)
		}
	}
	limit := g.ActiveLimit
	if limit <= 0 || limit > len(candidates) {
		limit = len(candidates)
	}
	for i, ev := range candidates {
		if i < limit {
			// 需求 1：非权威端在意见不一致时听从权威端——权威端没 SYNC 就不选
			if !authority && ev.p.Partner != nil && ev.p.Partner.State&STSync == 0 {
				ev.eligible = false
				ev.reason = BlockDeferPartner
				continue
			}
			ev.p.applySel(SelSelected, BlockNone, s, d, gid, tick)
		} else {
			ev.p.applySel(SelStandby, BlockNone, s, d, gid, tick)
		}
	}
	for _, ev := range evals {
		if ev.eligible || ev.p.Sel == SelStandby {
			continue
		}
		ev.p.applySel(SelIncompat, ev.reason, s, d, gid, tick)
	}

	// 需求 6：先按 Selected 数判定"选中可用性"，供 MUX 附着使用
	selected := 0
	for _, ev := range evals {
		if ev.p.Sel == SelSelected {
			selected++
		}
	}
	selOperational := selected >= g.MinLinks && selected > 0

	// MUX：Selected -> WAITING -> ATTACHED；对端 SYNC 即可附着，
	// 附着后本端宣告 COL；需求 7：看到对端 COL 才置 DIST 并承载流量。
	readyNow := []string{}
	for _, p := range ports {
		s.updateMux(p, g, selOperational, tick, d, gid)
		if p.Ready {
			readyNow = append(readyNow, p.Name)
		}
	}
	sort.Strings(readyNow)
	g.ReadyPorts = readyNow

	// 最终 Operational 以实际 Ready 成员为准（可承载流量的成员）
	wasUp := g.Operational
	g.Operational = len(readyNow) >= g.MinLinks && len(readyNow) > 0
	if g.Operational != wasUp {
		if g.Operational {
			g.UpTick = tick
			s.log(Event{Code: "group_up", Device: d.Name, Group: gid,
				Detail: fmt.Sprintf("%s 聚合组 %d 恢复可用（Ready 成员 %d，最少要求 %d）", d.Name, gid, len(readyNow), g.MinLinks)})
			s.closeRecovery(d.Name, gid, tick, "成员数达到最小值")
		} else {
			g.DownTick = tick
			s.log(Event{Code: "group_down", Device: d.Name, Group: gid,
				Detail: fmt.Sprintf("%s 聚合组 %d 断开（Ready 成员 %d < 最少要求 %d），上层应走备用路径", d.Name, gid, len(readyNow), g.MinLinks)})
			s.openRecovery(d.Name, gid, tick)
		}
	}
}

func (s *Sim) updateMux(p *Port, g *Group, selOperational bool, tick int64, d *Device, gid int) {
	oldMux := p.Mux
	oldReady := p.Ready

	canAttach := selOperational && p.Sel == SelSelected && p.Partner != nil &&
		!p.Timeout && p.Partner.State&STSync != 0

	switch {
	case !canAttach:
		p.Mux = MuxDetached
	case p.Mux == MuxDetached:
		p.Mux = MuxWaiting
		p.SinceTick = tick
	case p.Mux == MuxWaiting && tick-p.SinceTick >= 1:
		p.Mux = MuxAttached
		p.SinceTick = tick
	}
	if oldMux != p.Mux {
		s.log(Event{Code: "mux_" + string(p.Mux), Device: d.Name, Port: p.Name, Group: gid,
			Detail: fmt.Sprintf("%s.%s 收发状态机 %s -> %s", d.Name, p.Name, oldMux, p.Mux)})
	}

	// Ready：本端 SYNC+已附着(COL)，对端 SYNC+COL，且对端 COL 后本端才 DIST。
	localSync := p.Sel == SelSelected
	localCol := selOperational && p.Mux == MuxAttached
	peerSync := p.Partner != nil && p.Partner.State&STSync != 0
	peerCol := p.Partner != nil && p.Partner.State&STCollecting != 0
	localDist := localCol && peerCol
	p.Ready = localSync && localCol && localDist && peerSync && peerCol

	if p.Ready != oldReady {
		if p.Ready {
			p.ReadyEpoch++
			s.log(Event{Code: "member_join", Device: d.Name, Port: p.Name, Group: gid,
				Detail: fmt.Sprintf("%s.%s 成为聚合组 %d 的活动成员（epoch=%d）", d.Name, p.Name, gid, p.ReadyEpoch)})
		} else {
			reason := p.Block.label2()
			if reason == "" {
				reason = string(p.Sel) + "/" + string(p.Mux)
			}
			s.log(Event{Code: "member_exit", Device: d.Name, Port: p.Name, Group: gid,
				Detail: fmt.Sprintf("%s.%s 退出聚合组 %d 活动成员：%s", d.Name, p.Name, gid, reason)})
			s.openRecovery(d.Name, gid, tick)
		}
	}
}

func (p *Port) applySel(newSel SelState, reason BlockReason, s *Sim, d *Device, gid int, tick int64) {
	if p.Sel != newSel || p.Block != reason {
		old := p.Sel
		p.Sel = newSel
		p.Block = reason
		p.SinceTick = tick
		detail := fmt.Sprintf("%s.%s 选择状态 %s -> %s", d.Name, p.Name, old, newSel)
		if reason != BlockNone {
			detail += "，阻挡原因：" + reason.label2()
		}
		if newSel == SelStandby {
			detail = fmt.Sprintf("%s.%s 列为热备（端口优先级 %d，Active 名额已满）", d.Name, p.Name, p.Prio)
		}
		s.log(Event{Code: "sel_" + string(newSel), Device: d.Name, Port: p.Name, Group: gid, Detail: detail})
	}
}

// ---------------- 通告发送 ----------------

func (s *Sim) sendLACPDUs(d *Device, tick int64) {
	for _, p := range d.SortedPorts() {
		if !p.Enabled || p.Group == 0 {
			continue
		}
		cable := s.cableOf(p)
		if cable == nil || !cable.Up {
			continue
		}
		st := byte(STActivity | STAgg)
		if d.ShortTO {
			st |= STTimeout
		}
		if p.Sel == SelSelected {
			st |= STSync
		}
		if p.Ready || p.Mux == MuxAttached {
			st |= STCollecting
		}
		if p.Ready {
			st |= STDistrib
		}
		if p.Partner == nil {
			st |= STDefaulted
		}
		if p.Timeout {
			st |= STExpired
		}
		p.TxState = st
		from, to, q, ok := s.cableFromSide(cable, d.Name)
		if !ok {
			continue
		}
		_ = from
		pdu := &LACPDU{
			System: d.System, Key: p.Group, Port: p.Name, PortPrio: p.Prio,
			Speed: p.Speed, Duplex: p.Duplex, State: st,
		}
		*q = append(*q, &Packet{Kind: PktLACP, From: Endpoint{Device: d.Name, Port: p.Name}, To: to, LACP: pdu, GroupID: p.Group})
		p.Counters.LACPTx++
	}
}

// ---------------- 错误窗口与自动退出 ----------------

func (s *Sim) trimErrWindow(p *Port, tick int64) {
	out := p.ErrTicks[:0]
	for _, t := range p.ErrTicks {
		if tick-t <= ErrWindow {
			out = append(out, t)
		}
	}
	p.ErrTicks = out
}

func (s *Sim) noteError(p *Port, tick int64) {
	p.ErrTicks = append(p.ErrTicks, tick)
	if p.RetiredAt == 0 && len(p.ErrTicks) >= ErrRetireN {
		p.RetiredAt = tick
		s.log(Event{Code: "member_error_retire", Device: "", Port: p.Name, Group: p.Group,
			Detail: fmt.Sprintf("端口 %s 在 %d tick 内累计 %d 次错误，自动退出聚合", p.Name, ErrWindow, len(p.ErrTicks))})
	}
}

func (s *Sim) cableOf(p *Port) *Cable {
	if p.CableID == "" {
		return nil
	}
	return s.Cables[p.CableID]
}

// ---------------- 恢复时间测量 ----------------

func (s *Sim) recoveryKey(dev string, gid int) string {
	return fmt.Sprintf("%s@%d", dev, gid)
}

func (s *Sim) openRecovery(dev string, gid int, tick int64) {
	k := s.recoveryKey(dev, gid)
	if r, ok := s.recovery[k]; ok && r.RecoveredAt == 0 {
		return
	}
	s.recovery[k] = &GroupRecovery{GroupKey: k, DownAt: tick}
}

func (s *Sim) closeRecovery(dev string, gid int, tick int64, reason string) {
	k := s.recoveryKey(dev, gid)
	r, ok := s.recovery[k]
	if !ok || r.RecoveredAt != 0 {
		return
	}
	r.RecoveredAt = tick
	r.DurationTicks = tick - r.DownAt
	r.Reason = reason
	s.log(Event{Code: "recovery", Device: dev, Group: gid,
		Detail: fmt.Sprintf("%s 组 %d 流量恢复耗时 %d tick（%.1f 仿真秒）", dev, gid, r.DurationTicks, float64(r.DurationTicks)*float64(TickDurMS)/1000.0)})
}

// Recoveries 返回恢复测量快照。
func (s *Sim) Recoveries() []GroupRecovery {
	keys := make([]string, 0, len(s.recovery))
	for k := range s.recovery {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]GroupRecovery, 0, len(keys))
	for _, k := range keys {
		out = append(out, *s.recovery[k])
	}
	return out
}
