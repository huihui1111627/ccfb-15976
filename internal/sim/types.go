package sim

import (
	"fmt"
	"strings"
)

// 仿真时钟：一次 Tick = 1 个 LACP 秒。
const (
	TickDurMS  = 1000 // 一个 tick 对应的仿真毫秒数
	ShortTo    = 3    // 短超时：3 tick 收不到 LACPDU 即认为对端失效
	LongTo     = 9    // 长超时：9 tick
	ErrWindow  = 10   // 错误统计滑动窗口（tick）
	ErrRetireN = 5    // 窗口内错误数达到该阈值则成员自动退出
	Cooldown   = 8    // 故障/高错误端口冷却 tick 数后允许重新尝试加入
	MaxEvents  = 1000 // 事件环容量
)

// ---- LACP 状态位（PDU 中的 State 字段） ----
const (
	STActivity   = 0x01 // 主动模式
	STTimeout    = 0x02 // 短超时
	STAgg        = 0x04 // 允许聚合
	STSync       = 0x08 // 本端认为该链路已同步（选中）
	STCollecting = 0x10 // 本端可以收
	STDistrib    = 0x20 // 本端可以发
	STDefaulted  = 0x40 // 使用默认对端信息（没收到过 PDU）
	STExpired    = 0x80 // 超时
)

// SystemID LACP 系统标识：优先级小者说了算，相同则 MAC 字符串小者说了算。
type SystemID struct {
	Prio int    `json:"prio"`
	MAC  string `json:"mac"`
}

func (s SystemID) Less(o SystemID) bool {
	if s.Prio != o.Prio {
		return s.Prio < o.Prio
	}
	return s.MAC < o.MAC
}

func (s SystemID) String() string {
	return fmt.Sprintf("%d/%s", s.Prio, s.MAC)
}

// Endpoint 线缆的一端：设备名 + 端口名。
type Endpoint struct {
	Device string `json:"device"`
	Port   string `json:"port"`
}

func (e Endpoint) String() string { return e.Device + "." + e.Port }

// ---- 选择状态（Selection Logic） ----
type SelState string

const (
	SelUnselected SelState = "UNSELECTED"
	SelSelected   SelState = "SELECTED"
	SelStandby    SelState = "STANDBY"
	SelIncompat   SelState = "INCOMPATIBLE"
)

// ---- 收发控制状态（MUX） ----
type MuxState string

const (
	MuxDetached MuxState = "DETACHED"
	MuxWaiting  MuxState = "WAITING"
	MuxAttached MuxState = "ATTACHED"
)

// ---- 端口被挡在聚合外的原因 ----
type BlockReason string

const (
	BlockNone            BlockReason = ""
	BlockNoPartner       BlockReason = "NO_PARTNER"        // 收不到对端 PDU（线断/对端没配）
	BlockPartnerNoAgg    BlockReason = "PARTNER_NO_AGG"     // 对端端口未加入任何聚合组
	BlockSpeedDuplex     BlockReason = "SPEED_DUPLEX_MISMATCH"
	BlockWrongDevice     BlockReason = "WRONG_DEVICE"       // 线接错到别的设备
	BlockDifferentSystem BlockReason = "DIFFERENT_SYSTEM"   // 同组端口对端设备不一致
	BlockErrorRetired    BlockReason = "ERROR_RETIRED"      // 错误过多自动退出
	BlockCableDown       BlockReason = "CABLE_DOWN"         // 物理线缆断开
)

func (b BlockReason) Label() string {
	switch b {
	case BlockNoPartner:
		return "收不到对端通告(线断/对端未配聚合)"
	case BlockPartnerNoAgg:
		return "对端未配置聚合"
	case BlockSpeedDuplex:
		return "速率/双工不一致"
	case BlockWrongDevice:
		return "线缆接错设备"
	case BlockDifferentSystem:
		return "同组对端系统不一致"
	case BlockErrorRetired:
		return "错误过多自动退出"
	case BlockCableDown:
		return "物理线缆断开"
	}
	return ""
}

// Port 端口静态配置与 LACP 运行时状态。
type Port struct {
	Name       string `json:"name"`
	Group      int    `json:"group"`      // 聚合组 ID，0 表示未配置聚合
	Speed      int    `json:"speed"`      // Mbps
	Duplex     string `json:"duplex"`     // "full" / "half"
	Prio       int    `json:"prio"`       // 端口优先级，小者优先
	Enabled    bool   `json:"enabled"`    // 管理使能
	ExpPeerMAC string `json:"expPeerMac"` // 期望对端系统 MAC（空 = 不限制，接谁都行）

	// LACP 运行时
	Sel        SelState      `json:"sel"`
	Mux        MuxState      `json:"mux"`
	Block      BlockReason   `json:"blockReason"`
	Ready      bool          `json:"ready"`      // 两端都认可且双向使能，可承载流量
	ReadyEpoch int64         `json:"readyEpoch"` // 每次重新 Ready 的纪元号
	Partner    *PartnerInfo  `json:"partner"`
	TxState    byte          `json:"txState"`    // 本端最近一次发出的状态位
	LastPDU    int64         `json:"lastPdu"`    // 最近一次收到对端 PDU 的 tick
	Timeout    bool          `json:"timeout"`
	SinceTick  int64         `json:"sinceTick"`  // 当前 Sel/Mux 状态进入时间
	RetiredAt  int64         `json:"retiredAt"`  // 错误退出时刻，0 表示正常
	ErrTicks   []int64       `json:"-"`          // 窗口内出现错误的 tick
	CableID    string        `json:"cableId"`
	Counters   PortCounters  `json:"counters"`
}

// PartnerInfo 从对端 LACPDU 学到的信息。
type PartnerInfo struct {
	System    SystemID `json:"system"`
	Key       int      `json:"key"`    // 对端聚合组 ID
	Port      string   `json:"port"`   // 对端端口名
	Prio      int      `json:"portPrio"`
	Speed     int      `json:"speed"`
	Duplex    string   `json:"duplex"`
	State     byte     `json:"state"`
	LastSeen  int64    `json:"lastSeen"`
}

// PortCounters 单端口（单根线）统计。
type PortCounters struct {
	LACPRx        int64 `json:"lacpRx"`
	LACPTx        int64 `json:"lacpTx"`
	DataRx        int64 `json:"dataRx"`
	DataTx        int64 `json:"dataTx"`
	RxWrongPort   int64 `json:"rxWrongPort"`   // 从不该收的线收到的数据报文（丢弃）
	RxStale       int64 `json:"rxStale"`       // 对端旧纪元残留报文（丢弃，防乱序）
	RxNotReady    int64 `json:"rxNotReady"`    // 本端未 Ready 时收到的数据（丢弃）
	RxError       int64 `json:"rxError"`       // 线缆误码
	TxError       int64 `json:"txError"`       // 发送时线缆故障/误码
	RxLACPBlocked int64 `json:"rxLacpBlocked"` // 未配聚合端口收到 LACPDU（丢弃计数）
}

// Cable 模拟一根物理光纤。
type Cable struct {
	ID      string   `json:"id"`
	A       Endpoint `json:"a"`
	B       Endpoint `json:"b"`
	Up      bool     `json:"up"`
	ErrRate float64  `json:"errRate"` // 0..1 报文误码率
	// A->B 与 B->A 的在途报文，各占一个 tick 时延
	qAB []*Packet
	qBA []*Packet
}

// ---- 报文类型 ----
type PktKind int

const (
	PktLACP PktKind = iota
	PktData
)

// Packet 模拟网络报文。
type Packet struct {
	Kind    PktKind
	From    Endpoint
	To      Endpoint
	FlowID  string // 数据流 ID（数据报文）
	Seq     int64  // 该流的递增序列号
	Epoch   int64  // 发送成员的 ReadyEpoch
	GroupID int
	LACP    *LACPDU
}

// LACPDU LACP 通告（需求 7：携带本端该线能不能收、能不能发）。
type LACPDU struct {
	System    SystemID
	Key       int
	Port      string
	PortPrio  int
	Speed     int
	Duplex    string
	State     byte // 含 Collecting / Distributing / Sync / Agg 等位
}

// FlowTrack 一条上层数据流及其在聚合组上的调度状态。
type FlowTrack struct {
	ID         string `json:"id"`
	SrcDevice  string `json:"srcDevice"`
	DstDevice  string `json:"dstDevice"`
	GroupID    int    `json:"group"`
	MemberPort string `json:"memberPort"` // 当前哈希选中的成员（本端端口名）
	MemberEpoch int64 `json:"memberEpoch"`
	NextSeq    int64  `json:"nextSeq"`    // 下一个待发序号
	LastSeq    int64  `json:"lastSeq"`    // 最近发出的序号
	TxPkts     int64  `json:"txPkts"`
	RxPkts     int64  `json:"rxPkts"`
	Reordered  int64  `json:"reordered"`  // 乱序报文数
	Stalled    bool   `json:"stalled"`    // 当前无可用成员
}

// Service 上层业务：一组流 + 组断开后的备用路径。
type Service struct {
	Name       string  `json:"name"`
	SrcDevice  string  `json:"srcDevice"`
	DstDevice  string  `json:"dstDevice"`
	GroupID    int     `json:"group"`
	FlowCount  int     `json:"flowCount"`
	RatePerFlow int    `json:"ratePerFlow"` // 每 tick 每流报文数
	BackupCable string `json:"backupCable"` // 备用路径线缆 ID（可空）
	Flows      []*FlowTrack `json:"-"`
	BackupPkts int64   `json:"backupPkts"`
}

// Event 状态变化事件（协商过程与成员加入/退出时间线）。
type Event struct {
	Tick   int64  `json:"tick"`
	TimeMS int64  `json:"timeMs"`
	Code   string `json:"code"`
	Device string `json:"device"`
	Group  int    `json:"group"`
	Port   string `json:"port"`
	Detail string `json:"detail"`
}

// EventRing 固定容量事件环。
type EventRing struct {
	Events []Event `json:"events"`
}

func (r *EventRing) add(e Event) {
	r.Events = append(r.Events, e)
	if len(r.Events) > MaxEvents {
		r.Events = r.Events[len(r.Events)-MaxEvents:]
	}
}

// Group 聚合组配置与运行时。
type Group struct {
	ID          int    `json:"id"`
	MinLinks    int    `json:"minLinks"`
	ActiveLimit int    `json:"activeLimit"` // 最多 Active 成员数，其余热备（需求 8），0 = 不限
	Operational bool   `json:"operational"` // 成员数 >= MinLinks
	UpTick      int64  `json:"upTick"`      // 最近一次变为 Operational 的 tick
	DownTick    int64  `json:"downTick"`    // 最近一次变为断开的 tick
	ReadyPorts  []string `json:"readyPorts"`
}

// Device 模拟一台交换机/控制柜。
type Device struct {
	Name     string           `json:"name"`
	System   SystemID         `json:"system"`
	ShortTO  bool             `json:"shortTimeout"`
	Ports    map[string]*Port `json:"ports"`
	Groups   map[int]*Group   `json:"groups"`
}

// GroupRecovery 成员变化后流量恢复时间测量。
type GroupRecovery struct {
	GroupKey    string `json:"groupKey"` // 设备名@组ID
	DownAt      int64  `json:"downAt"`
	RecoveredAt int64  `json:"recoveredAt"`
	DurationTicks int64 `json:"durationTicks"`
	Reason      string `json:"reason"`
}

// 供 selftest 使用的随机源接口（固定种子）。
type rng interface {
	Float64() float64
	Intn(n int) int
}

func stateString(s byte) string {
	var b []string
	if s&STActivity != 0 {
		b = append(b, "ACT")
	}
	if s&STTimeout != 0 {
		b = append(b, "SHORT")
	}
	if s&STAgg != 0 {
		b = append(b, "AGG")
	}
	if s&STSync != 0 {
		b = append(b, "SYNC")
	}
	if s&STCollecting != 0 {
		b = append(b, "COL")
	}
	if s&STDistrib != 0 {
		b = append(b, "DIST")
	}
	if s&STDefaulted != 0 {
		b = append(b, "DEF")
	}
	if s&STExpired != 0 {
		b = append(b, "EXP")
	}
	return strings.Join(b, "|")
}
