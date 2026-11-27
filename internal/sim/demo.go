package sim

// BuildDemo 构造演示拓扑：
// D1(优先级 100) 与 D2(优先级 200) 之间聚合组 100 共 4 根光纤，
// 另有 D3 用于模拟"线接错到别的设备"，以及一条组外备用路径。
func BuildDemo(seed int64) *Sim {
	s := NewSim(seed)
	d1 := s.AddDevice("D1-中控室", 100, "aa:00:00:00:00:01", true)
	d2 := s.AddDevice("D2-晒盐场", 200, "aa:00:00:00:00:02", true)
	d3 := s.AddDevice("D3-隔壁柜", 300, "aa:00:00:00:00:03", true)

	ports1 := []*Port{
		{Name: "Gi1/0/1", Group: 100, Speed: 1000, Duplex: "full", Prio: 100, Enabled: true, ExpPeerMAC: "aa:00:00:00:00:02"},
		{Name: "Gi1/0/2", Group: 100, Speed: 1000, Duplex: "full", Prio: 200, Enabled: true, ExpPeerMAC: "aa:00:00:00:00:02"},
		{Name: "Gi1/0/3", Group: 100, Speed: 1000, Duplex: "full", Prio: 300, Enabled: true, ExpPeerMAC: "aa:00:00:00:00:02"},
		{Name: "Gi1/0/4", Group: 100, Speed: 1000, Duplex: "full", Prio: 400, Enabled: true, ExpPeerMAC: "aa:00:00:00:00:02"},
		// 备用路径端口（不属于聚合组）
		{Name: "Gi1/0/9", Group: 0, Speed: 1000, Duplex: "full", Prio: 900, Enabled: true},
	}
	for _, p := range ports1 {
		d1.AddPort(p)
	}
	ports2 := []*Port{
		{Name: "Gi2/0/1", Group: 100, Speed: 1000, Duplex: "full", Prio: 100, Enabled: true, ExpPeerMAC: "aa:00:00:00:00:01"},
		{Name: "Gi2/0/2", Group: 100, Speed: 1000, Duplex: "full", Prio: 200, Enabled: true, ExpPeerMAC: "aa:00:00:00:00:01"},
		{Name: "Gi2/0/3", Group: 100, Speed: 1000, Duplex: "full", Prio: 300, Enabled: true, ExpPeerMAC: "aa:00:00:00:00:01"},
		{Name: "Gi2/0/4", Group: 100, Speed: 1000, Duplex: "full", Prio: 400, Enabled: true, ExpPeerMAC: "aa:00:00:00:00:01"},
		{Name: "Gi2/0/9", Group: 0, Speed: 1000, Duplex: "full", Prio: 900, Enabled: true},
	}
	for _, p := range ports2 {
		d2.AddPort(p)
	}
	// D3 上的端口：接到这里即"接错设备"
	d3.AddPort(&Port{Name: "Gi3/0/1", Group: 100, Speed: 1000, Duplex: "full", Prio: 100, Enabled: true, ExpPeerMAC: "aa:00:00:00:00:99"})
	d3.AddPort(&Port{Name: "Gi3/0/9", Group: 0, Speed: 1000, Duplex: "full", Prio: 900, Enabled: true})

	s.AddCable("F1", Endpoint{"D1-中控室", "Gi1/0/1"}, Endpoint{"D2-晒盐场", "Gi2/0/1"})
	s.AddCable("F2", Endpoint{"D1-中控室", "Gi1/0/2"}, Endpoint{"D2-晒盐场", "Gi2/0/2"})
	s.AddCable("F3", Endpoint{"D1-中控室", "Gi1/0/3"}, Endpoint{"D2-晒盐场", "Gi2/0/3"})
	s.AddCable("F4", Endpoint{"D1-中控室", "Gi1/0/4"}, Endpoint{"D2-晒盐场", "Gi2/0/4"})
	s.AddCable("F-BACKUP", Endpoint{"D1-中控室", "Gi1/0/9"}, Endpoint{"D2-晒盐场", "Gi2/0/9"})

	// 最少 2 根成员；最多 Active 2 根，其余热备（需求 6、8）
	s.SetGroupConfig("D1-中控室", 100, 2, 2)
	s.SetGroupConfig("D2-晒盐场", 100, 2, 2)

	s.AddService(&Service{
		Name: "视频与SCADA", SrcDevice: "D1-中控室", DstDevice: "D2-晒盐场",
		GroupID: 100, FlowCount: 8, RatePerFlow: 3, BackupCable: "F-BACKUP",
	})
	return s
}
