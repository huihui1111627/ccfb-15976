package selftest

import (
	"fmt"
	"strings"
)

// Summary 运行全部场景并返回可读报告。
func Summary() string {
	var b strings.Builder
	allOK := true
	for _, sc := range All() {
		r := Run(sc)
		status := "PASS"
		if !r.OK() {
			status = "FAIL"
			allOK = false
		}
		fmt.Fprintf(&b, "==== %s (seed=%d, ticks=%d) => %s，事件 %d 条，最大恢复 %d tick ====\n",
			r.Name, r.Seed, r.Ticks, status, r.Events, r.MaxRecoverTicks)
		for _, f := range r.Failures {
			fmt.Fprintf(&b, "  [失败] %s\n", f.Error())
		}
		for _, rec := range r.Recoveries {
			dur := "未恢复"
			if rec.RecoveredAt != 0 {
				dur = fmt.Sprintf("%d tick (%.1fs 仿真时间)", rec.DurationTicks, float64(rec.DurationTicks))
			}
			fmt.Fprintf(&b, "  恢复测量 %s: 故障@%d -> %s，原因=%s\n",
				rec.GroupKey, rec.DownAt, dur, rec.Reason)
		}
	}
	if allOK {
		b.WriteString("\n全部场景通过：无乱序、流量只走双向认可成员、最小成员规则生效、恢复时间已测量。\n")
	} else {
		b.WriteString("\n存在失败场景，未达到交付标准。\n")
	}
	return b.String()
}

// AllOK 供 CLI 判断退出码。
func AllOK() bool {
	for _, sc := range All() {
		if !Run(sc).OK() {
			return false
		}
	}
	return true
}
