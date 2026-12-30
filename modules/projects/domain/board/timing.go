// 任务计划约束属于项目。估算分钟只供安排执行时间，与工作量点数、实际耗时以及日程执行记录独立。
package board

import (
	"errors"
	"time"
)

// Timing 保存预计执行分钟和可选的最早开始时刻。使用带时区的绝对时刻，跨设备不按本机时区重新解释。
type Timing struct {
	Minutes  int    `json:"minutes,omitempty"`
	Earliest string `json:"earliest,omitempty"`
}

// Validate 无参数，返回时长或绝对时刻格式错误。长任务允许跨日分次安排，不能被单日容量截断。
func (p *Timing) Validate() error {
	if p == nil {
		return nil
	}
	if p.Minutes < 0 || p.Minutes > 1000000 {
		return errors.New("排程估算须为 0 至 1000000 分钟")
	}
	if p.Earliest != "" {
		t, err := time.Parse(time.RFC3339Nano, p.Earliest)
		if err != nil || t.Year() < 1 {
			return errors.New("最早开始时间需要包含有效日期和时区")
		}
	}
	return nil
}

// Edit 接收 prior（可选原计划），返回规范计划指针或输入错误。省略保留旧端未知字段，显式空对象才清除。
func (p *Timing) Edit(prior *Timing) (*Timing, error) {
	if p == nil {
		return prior, nil
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	value := *p
	if value == (Timing{}) {
		return nil, nil
	}
	if value.Earliest != "" {
		t, _ := time.Parse(time.RFC3339Nano, value.Earliest)
		value.Earliest = t.UTC().Format(time.RFC3339Nano)
	}
	return &value, nil
}

// Same 接收 other（可选计划），返回两个计划的值是否相等，无错误。重试时不同指针仍可表示同一份输入。
func (p *Timing) Same(other *Timing) bool {
	return p == other || p != nil && other != nil && *p == *other
}
