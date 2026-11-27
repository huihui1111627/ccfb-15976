package selftest

import "testing"

// TestAllScenarios 固定种子自测：任何不变量被破坏即失败。
func TestAllScenarios(t *testing.T) {
	for _, sc := range All() {
		t.Run(sc.Name, func(t *testing.T) {
			r := Run(sc)
			for _, f := range r.Failures {
				t.Errorf("%s", f.Error())
			}
			t.Logf("事件 %d 条，最大恢复耗时 %d tick，恢复测量 %d 次",
				r.Events, r.MaxRecoverTicks, len(r.Recoveries))
		})
	}
}
