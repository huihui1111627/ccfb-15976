package sim

import (
	"fmt"
	"hash/fnv"
	"sort"
)

// AddService 在上层业务与聚合组之间建立一组数据流。
func (s *Sim) AddService(svc *Service) {
	for i := 0; i < svc.FlowCount; i++ {
		f := &FlowTrack{
			ID:        fmt.Sprintf("%s-flow%02d", svc.Name, i+1),
			SrcDevice: svc.SrcDevice,
			DstDevice: svc.DstDevice,
			GroupID:   svc.GroupID,
		}
		svc.Flows = append(svc.Flows, f)
		s.flows[f.ID] = f
	}
	s.Services = append(s.Services, svc)
}

func fnvHash(s string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(s))
	return h.Sum32()
}

// pickMember 按流 ID 在 Ready 成员集合上做稳定哈希。
func pickMember(flowID string, ready []string) string {
	if len(ready) == 0 {
		return ""
	}
	return ready[fnvHash(flowID)%uint32(len(ready))]
}

func (s *Sim) runTraffic(tick int64) {
	for _, svc := range s.Services {
		d := s.Devices[svc.SrcDevice]
		g := d.Groups[svc.GroupID]
		ready := append([]string{}, g.ReadyPorts...)
		sort.Strings(ready)

		for _, f := range svc.Flows {
			// 仅在旧成员失效/纪元变化时重新哈希，尽量不搬动健康流
			var mp *Port
			if f.MemberPort != "" {
				mp = d.Ports[f.MemberPort]
			}
			if mp == nil || !mp.Ready {
				f.MemberPort = pickMember(f.ID, ready)
				if mp2 := d.Ports[f.MemberPort]; mp2 != nil {
					f.MemberEpoch = mp2.ReadyEpoch
				}
			} else if mp.ReadyEpoch != f.MemberEpoch {
				f.MemberEpoch = mp.ReadyEpoch
			}
			f.Stalled = f.MemberPort == ""

			wasStalled := f.Stalled
			for n := 0; n < svc.RatePerFlow; n++ {
				if f.Stalled {
					// 需求 6：组断开，上层走备用路径
					if svc.BackupCable != "" {
						s.sendBackup(svc, f, tick)
					}
					continue
				}
				s.sendOnMember(svc, f, tick)
			}
			if wasStalled != f.Stalled {
				if f.Stalled {
					s.log(Event{Code: "flow_stall", Device: svc.SrcDevice, Group: svc.GroupID,
						Detail: fmt.Sprintf("流 %s 无可用成员，暂停发送", f.ID)})
				} else {
					s.log(Event{Code: "flow_resume", Device: svc.SrcDevice, Group: svc.GroupID,
						Detail: fmt.Sprintf("流 %s 恢复到成员 %s", f.ID, f.MemberPort)})
				}
			}
		}
	}
}

func (s *Sim) sendOnMember(svc *Service, f *FlowTrack, tick int64) {
	d := s.Devices[svc.SrcDevice]
	p := d.Ports[f.MemberPort]
	if p == nil || !p.Ready {
		f.Stalled = true
		return
	}
	cable := s.cableOf(p)
	if cable == nil || !cable.Up {
		f.Stalled = true
		return
	}
	f.NextSeq++
	f.LastSeq = f.NextSeq
	pkt := &Packet{
		Kind:    PktData,
		From:    Endpoint{Device: svc.SrcDevice, Port: p.Name},
		FlowID:  f.ID,
		Seq:     f.NextSeq,
		Epoch:   p.ReadyEpoch,
		GroupID: svc.GroupID,
	}
	from, to, q, ok := s.cableFromSide(cable, svc.SrcDevice)
	if !ok {
		return
	}
	_ = from
	if cable.ErrRate > 0 && s.Rand.Float64() < cable.ErrRate {
		p.Counters.TxError++
		s.noteError(p, tick)
		return
	}
	pkt.To = to
	*q = append(*q, pkt)
	p.Counters.DataTx++
	f.TxPkts++
}

func (s *Sim) sendBackup(svc *Service, f *FlowTrack, tick int64) {
	cable, ok := s.Cables[svc.BackupCable]
	if !ok || !cable.Up {
		return
	}
	var from, to Endpoint
	var q *[]*Packet
	from, to, q, ok = s.cableFromSide(cable, svc.SrcDevice)
	if !ok {
		return
	}
	_ = from
	f.NextSeq++
	f.LastSeq = f.NextSeq
	*q = append(*q, &Packet{
		Kind: PktData, From: Endpoint{Device: svc.SrcDevice, Port: from.Port}, To: to,
		FlowID: f.ID, Seq: f.NextSeq, Epoch: -1, GroupID: 0,
	})
	svc.BackupPkts++
	if p := s.Port(from); p != nil {
		p.Counters.DataTx++
	}
}
