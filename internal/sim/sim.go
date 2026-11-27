package sim

import (
	"fmt"
	"math/rand"
	"sort"
)

// Sim 整个仿真网络。
type Sim struct {
	Tick    int64                       `json:"tick"`
	Devices map[string]*Device          `json:"devices"`
	Cables  map[string]*Cable           `json:"cables"`
	Services []*Service                 `json:"services"`
	Events  *EventRing                  `json:"events"`
	Rand    *rand.Rand                  `json:"rand"`
	AutoTraffic bool                     `json:"autoTraffic"` // Tick 时是否自动产生业务流量
	Paused  bool                        `json:"paused"`

	// 端口 -> 线缆、线缆 -> 端口的索引
	portCable map[string]map[string]string // device -> port -> cableID
	cablePort map[string][2]Endpoint       // cableID -> 两端

	// 恢复时间测量
	recovery map[string]*GroupRecovery

	// 流量跟踪
	flows  map[string]*FlowTrack          // flowID -> 流
	rxSeqs map[string]int64               // 接收设备|flowID -> 最后收到的序号
}

// NewSim 以固定种子创建空仿真。
func NewSim(seed int64) *Sim {
	return &Sim{
		Devices:     map[string]*Device{},
		Cables:      map[string]*Cable{},
		Services:    nil,
		Events:      &EventRing{},
		Rand:        rand.New(rand.NewSource(seed)),
		AutoTraffic: true,
		portCable:   map[string]map[string]string{},
		cablePort:   map[string][2]Endpoint{},
		recovery:    map[string]*GroupRecovery{},
		flows:       map[string]*FlowTrack{},
		rxSeqs:      map[string]int64{},
	}
}

// ---- 拓扑构建 ----

func (s *Sim) AddDevice(name string, prio int, mac string, shortTO bool) *Device {
	d := &Device{
		Name:    name,
		System:  SystemID{Prio: prio, MAC: mac},
		ShortTO: shortTO,
		Ports:   map[string]*Port{},
		Groups:  map[int]*Group{},
	}
	s.Devices[name] = d
	s.portCable[name] = map[string]string{}
	return d
}

func (d *Device) AddPort(p *Port) {
	if p.Group != 0 {
		if _, ok := d.Groups[p.Group]; !ok {
			d.Groups[p.Group] = &Group{ID: p.Group, MinLinks: 1, ActiveLimit: 0}
		}
	}
	p.Sel = SelUnselected
	p.Mux = MuxDetached
	p.SinceTick = 0
	d.Ports[p.Name] = p
}

// SetGroupConfig 配置最小成员数与 Active 成员上限（热备）。
func (s *Sim) SetGroupConfig(device string, gid, minLinks, activeLimit int) {
	d := s.Devices[device]
	g, ok := d.Groups[gid]
	if !ok {
		g = &Group{ID: gid, MinLinks: 1}
		d.Groups[gid] = g
	}
	g.MinLinks = minLinks
	g.ActiveLimit = activeLimit
}

// AddCable 连接两个设备的端口。
func (s *Sim) AddCable(id string, a, b Endpoint) *Cable {
	c := &Cable{ID: id, A: a, B: b, Up: true}
	s.Cables[id] = c
	s.portCable[a.Device][a.Port] = id
	s.portCable[b.Device][b.Port] = id
	s.cablePort[id] = [2]Endpoint{a, b}
	if pa := s.Port(a); pa != nil {
		pa.CableID = id
	}
	if pb := s.Port(b); pb != nil {
		pb.CableID = id
	}
	return c
}

// ---- 查找辅助 ----

func (s *Sim) Port(e Endpoint) *Port {
	if d, ok := s.Devices[e.Device]; ok {
		return d.Ports[e.Port]
	}
	return nil
}

func (s *Sim) cableFromSide(c *Cable, dev string) (from, to Endpoint, q *[]*Packet, ok bool) {
	if c.A.Device == dev {
		return c.A, c.B, &c.qAB, true
	}
	if c.B.Device == dev {
		return c.B, c.A, &c.qBA, true
	}
	return Endpoint{}, Endpoint{}, nil, false
}

// ---- 故障/配置操作（网页与自测共用） ----

func (s *Sim) SetCableUp(id string, up bool) error {
	c, ok := s.Cables[id]
	if !ok {
		return fmt.Errorf("线缆 %s 不存在", id)
	}
	if c.Up == up {
		return nil
	}
	c.Up = up
	if !up {
		// 物理断开：在途报文全部丢弃
		c.qAB = nil
		c.qBA = nil
	}
	s.log(Event{
		Code:   "cable_" + onoff(up),
		Detail: fmt.Sprintf("线缆 %s(%s<->%s) %s", id, c.A, c.B, cnUp(up)),
	})
	return nil
}

// Rewire 把线缆的一端改接到另一个端口（模拟接错线）。
func (s *Sim) Rewire(cableID string, side string, newEP Endpoint) error {
	c, ok := s.Cables[cableID]
	if !ok {
		return fmt.Errorf("线缆 %s 不存在", cableID)
	}
	var old Endpoint
	if side == "a" {
		old = c.A
		c.A = newEP
	} else if side == "b" {
		old = c.B
		c.B = newEP
	} else {
		return fmt.Errorf("side 必须是 a 或 b")
	}
	delete(s.portCable[old.Device], old.Port)
	if po := s.Port(old); po != nil {
		po.CableID = ""
	}
	s.portCable[newEP.Device][newEP.Port] = cableID
	if pn := s.Port(newEP); pn != nil {
		pn.CableID = cableID
	}
	s.cablePort[cableID] = [2]Endpoint{c.A, c.B}
	c.qAB, c.qBA = nil, nil
	s.log(Event{
		Code:   "cable_rewire",
		Detail: fmt.Sprintf("线缆 %s 改接：%s -> %s", cableID, old, newEP),
	})
	return nil
}

func (s *Sim) SetPortEnabled(dev, port string, enabled bool) error {
	p := s.Port(Endpoint{Device: dev, Port: port})
	if p == nil {
		return fmt.Errorf("端口 %s.%s 不存在", dev, port)
	}
	p.Enabled = enabled
	s.log(Event{
		Code:   "port_admin",
		Device: dev,
		Port:   port,
		Group:  p.Group,
		Detail: fmt.Sprintf("%s.%s 管理%s", dev, port, cnUp(enabled)),
	})
	return nil
}

// SetPortGroup 把端口加入/移出聚合组（gid=0 表示取消聚合，模拟一端没配）。
func (s *Sim) SetPortGroup(dev, port string, gid int) error {
	p := s.Port(Endpoint{Device: dev, Port: port})
	if p == nil {
		return fmt.Errorf("端口 %s.%s 不存在", dev, port)
	}
	d := s.Devices[dev]
	old := p.Group
	p.Group = gid
	p.Partner = nil
	p.Timeout = false
	if gid != 0 {
		if _, ok := d.Groups[gid]; !ok {
			d.Groups[gid] = &Group{ID: gid, MinLinks: 1}
		}
	}
	s.log(Event{
		Code:   "port_group_cfg",
		Device: dev,
		Port:   port,
		Group:  gid,
		Detail: fmt.Sprintf("%s.%s 聚合组 %d -> %d", dev, port, old, gid),
	})
	return nil
}

func (s *Sim) SetPortSpeedDuplex(dev, port string, speed int, duplex string) error {
	p := s.Port(Endpoint{Device: dev, Port: port})
	if p == nil {
		return fmt.Errorf("端口 %s.%s 不存在", dev, port)
	}
	old := fmt.Sprintf("%dM/%s", p.Speed, p.Duplex)
	p.Speed, p.Duplex = speed, duplex
	s.log(Event{
		Code:   "port_layer_cfg",
		Device: dev,
		Port:   port,
		Group:  p.Group,
		Detail: fmt.Sprintf("%s.%s 速率双工 %s -> %dM/%s", dev, port, old, speed, duplex),
	})
	return nil
}

func (s *Sim) SetCableErrRate(id string, rate float64) error {
	c, ok := s.Cables[id]
	if !ok {
		return fmt.Errorf("线缆 %s 不存在", id)
	}
	c.ErrRate = rate
	s.log(Event{
		Code:   "cable_errrate",
		Detail: fmt.Sprintf("线缆 %s 误码率设为 %.2f", id, rate),
	})
	return nil
}

func (s *Sim) log(e Event) {
	e.Tick = s.Tick
	e.TimeMS = s.Tick * TickDurMS
	s.Events.add(e)
}

func onoff(up bool) string {
	if up {
		return "up"
	}
	return "down"
}

func cnUp(up bool) string {
	if up {
		return "使能/接通"
	}
	return "禁用/断开"
}

// SortedPorts 按名称稳定排序返回设备端口。
func (d *Device) SortedPorts() []*Port {
	out := make([]*Port, 0, len(d.Ports))
	for _, p := range d.Ports {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Sim) groupPorts(d *Device, gid int) []*Port {
	var out []*Port
	for _, p := range d.Ports {
		if p.Group == gid {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Prio != out[j].Prio {
			return out[i].Prio < out[j].Prio
		}
		return out[i].Name < out[j].Name
	})
	return out
}
