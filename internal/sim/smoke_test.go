package sim

import (
	"fmt"
	"testing"
)

func TestSmoke(t *testing.T) {
	s := BuildDemo(42)
	for i := 0; i < 12; i++ {
		s.Step()
	}
	snap := s.Snapshot()
	for _, d := range snap.Devices {
		fmt.Printf("设备 %s 权威=%v\n", d.Name, d.Authority)
		for _, g := range d.Groups {
			fmt.Printf("  组 %d operational=%v ready=%v\n", g.ID, g.Operational, g.ReadyPorts)
		}
		for _, p := range d.Ports {
			fmt.Printf("  端口 %s sel=%s mux=%s ready=%v block=[%s] tx=%s dataTx=%d dataRx=%d\n",
				p.Name, p.Sel, p.Mux, p.Ready, p.BlockLabel, p.TxState, p.Counters.DataTx, p.Counters.DataRx)
		}
	}
	for _, sv := range snap.Services {
		for _, f := range sv.Flows {
			fmt.Printf("流 %s 成员=%s seq=%d tx=%d rx=%d reorder=%d stalled=%v\n", f.ID, f.MemberPort, f.NextSeq, f.TxPkts, f.RxPkts, f.Reordered, f.Stalled)
		}
	}
}
