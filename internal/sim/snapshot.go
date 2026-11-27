package sim

import "sort"

// 以下 DTO 把仿真状态整理成网页直接渲染的结构。

type PortView struct {
	Name        string       `json:"name"`
	Group       int          `json:"group"`
	Speed       int          `json:"speed"`
	Duplex      string       `json:"duplex"`
	Prio        int          `json:"prio"`
	Enabled     bool         `json:"enabled"`
	Sel         string       `json:"sel"`
	Mux         string       `json:"mux"`
	Ready       bool         `json:"ready"`
	ReadyEpoch  int64        `json:"readyEpoch"`
	BlockReason string       `json:"blockReason"`
	BlockLabel  string       `json:"blockLabel"`
	TxState     string       `json:"txState"`
	TxStateBits byte         `json:"txStateBits"`
	Timeout     bool         `json:"timeout"`
	CableID     string       `json:"cableId"`
	Partner     *PartnerView `json:"partner"`
	Counters    PortCounters `json:"counters"`
	SinceMS     int64        `json:"sinceMs"`
	ErrWindow   int          `json:"errWindowCount"`
}

type PartnerView struct {
	System     string `json:"system"`
	MAC        string `json:"mac"`
	Key        int    `json:"key"`
	Port       string `json:"port"`
	Speed      int    `json:"speed"`
	Duplex     string `json:"duplex"`
	State      string `json:"state"`
	LastSeenMS int64  `json:"lastSeenMs"`
}

type GroupView struct {
	ID          int      `json:"id"`
	MinLinks    int      `json:"minLinks"`
	ActiveLimit int      `json:"activeLimit"`
	Operational bool     `json:"operational"`
	ReadyPorts  []string `json:"readyPorts"`
	UpAtMS      int64    `json:"upAtMs"`
	DownAtMS    int64    `json:"downAtMs"`
}

type DeviceView struct {
	Name      string                `json:"name"`
	Prio      int                   `json:"prio"`
	MAC       string                `json:"mac"`
	Authority bool                  `json:"authority"` // 相对聚合对端是否为权威端
	Groups    []GroupView           `json:"groups"`
	Ports     []PortView            `json:"ports"`
}

type CableView struct {
	ID      string   `json:"id"`
	A       Endpoint `json:"a"`
	B       Endpoint `json:"b"`
	Up      bool     `json:"up"`
	ErrRate float64  `json:"errRate"`
	Queued  int      `json:"queued"`
}

type FlowView struct {
	ID          string `json:"id"`
	MemberPort  string `json:"memberPort"`
	MemberEpoch int64  `json:"memberEpoch"`
	NextSeq     int64  `json:"nextSeq"`
	TxPkts      int64  `json:"txPkts"`
	RxPkts      int64  `json:"rxPkts"`
	Reordered   int64  `json:"reordered"`
	Stalled     bool   `json:"stalled"`
}

type ServiceView struct {
	Name        string     `json:"name"`
	SrcDevice   string     `json:"srcDevice"`
	DstDevice   string     `json:"dstDevice"`
	GroupID     int        `json:"groupId"`
	BackupCable string     `json:"backupCable"`
	BackupPkts  int64      `json:"backupPkts"`
	Flows       []FlowView `json:"flows"`
}

type Snapshot struct {
	Tick       int64           `json:"tick"`
	TimeMS     int64           `json:"timeMs"`
	Paused     bool            `json:"paused"`
	Devices    []DeviceView    `json:"devices"`
	Cables     []CableView     `json:"cables"`
	Services   []ServiceView   `json:"services"`
	Events     []Event         `json:"events"`
	Recoveries []GroupRecovery `json:"recoveries"`
}

func (s *Sim) Snapshot() Snapshot {
	snap := Snapshot{
		Tick: s.Tick, TimeMS: s.Tick * TickDurMS, Paused: s.Paused,
		Events: append([]Event{}, s.Events.Events...),
		Recoveries: s.Recoveries(),
	}
	names := make([]string, 0, len(s.Devices))
	for n := range s.Devices {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		d := s.Devices[n]
		dv := DeviceView{Name: d.Name, Prio: d.System.Prio, MAC: d.System.MAC}
		gids := make([]int, 0, len(d.Groups))
		for g := range d.Groups {
			gids = append(gids, g)
		}
		sort.Ints(gids)
		for _, gid := range gids {
			g := d.Groups[gid]
			dv.Groups = append(dv.Groups, GroupView{
				ID: g.ID, MinLinks: g.MinLinks, ActiveLimit: g.ActiveLimit,
				Operational: g.Operational, ReadyPorts: append([]string{}, g.ReadyPorts...),
				UpAtMS: g.UpTick * TickDurMS, DownAtMS: g.DownTick * TickDurMS,
			})
		}
		// 权威端标记：组内任意一个学到对端系统的端口即可判断
		for _, p := range d.SortedPorts() {
			pv := s.portView(p)
			dv.Ports = append(dv.Ports, pv)
			if p.Partner != nil && p.Group != 0 {
				dv.Authority = d.System.Less(p.Partner.System)
			}
		}
		snap.Devices = append(snap.Devices, dv)
	}
	cids := make([]string, 0, len(s.Cables))
	for id := range s.Cables {
		cids = append(cids, id)
	}
	sort.Strings(cids)
	for _, id := range cids {
		c := s.Cables[id]
		snap.Cables = append(snap.Cables, CableView{
			ID: id, A: c.A, B: c.B, Up: c.Up, ErrRate: c.ErrRate,
			Queued: len(c.qAB) + len(c.qBA),
		})
	}
	for _, svc := range s.Services {
		sv := ServiceView{
			Name: svc.Name, SrcDevice: svc.SrcDevice, DstDevice: svc.DstDevice,
			GroupID: svc.GroupID, BackupCable: svc.BackupCable, BackupPkts: svc.BackupPkts,
		}
		for _, f := range svc.Flows {
			sv.Flows = append(sv.Flows, FlowView{
				ID: f.ID, MemberPort: f.MemberPort, MemberEpoch: f.MemberEpoch,
				NextSeq: f.NextSeq, TxPkts: f.TxPkts, RxPkts: f.RxPkts,
				Reordered: f.Reordered, Stalled: f.Stalled,
			})
		}
		snap.Services = append(snap.Services, sv)
	}
	return snap
}

func (s *Sim) portView(p *Port) PortView {
	pv := PortView{
		Name: p.Name, Group: p.Group, Speed: p.Speed, Duplex: p.Duplex, Prio: p.Prio,
		Enabled: p.Enabled, Sel: string(p.Sel), Mux: string(p.Mux), Ready: p.Ready,
		ReadyEpoch: p.ReadyEpoch, BlockReason: string(p.Block), BlockLabel: p.Block.label2(),
		TxState: stateString(p.TxState), TxStateBits: p.TxState, Timeout: p.Timeout,
		CableID: p.CableID, Counters: p.Counters, SinceMS: p.SinceTick * TickDurMS,
		ErrWindow: len(p.ErrTicks),
	}
	if p.Partner != nil {
		pv.Partner = &PartnerView{
			System: p.Partner.System.String(), MAC: p.Partner.System.MAC, Key: p.Partner.Key,
			Port: p.Partner.Port, Speed: p.Partner.Speed, Duplex: p.Partner.Duplex,
			State: stateString(p.Partner.State), LastSeenMS: p.Partner.LastSeen * TickDurMS,
		}
	}
	return pv
}
