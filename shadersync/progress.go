package main

import (
	"fmt"
	"time"
)

// Meter turns progress samples into a line with speed and time left.
type Meter struct {
	phase        string
	start, lastT time.Time
	lastD        int64
	rate         float64 // bytes per second, smoothed
}

// Text is the progress line, such as
// "Downloading: 4.21 GB of 7.44 GB (56%), 38.6 MB/s, about 1 min 25 s left".
func (m *Meter) Text(phase string, done, total int64, now time.Time) string {
	if phase != m.phase || done < m.lastD {
		*m = Meter{phase: phase, start: now, lastT: now}
	}
	if dt := now.Sub(m.lastT).Seconds(); dt >= 1 {
		inst := float64(done-m.lastD) / dt
		if m.rate == 0 {
			m.rate = inst
		} else {
			m.rate = 0.7*m.rate + 0.3*inst
		}
		m.lastT, m.lastD = now, done
	}
	s := fmt.Sprintf("%s: %s of %s (%d%%)", phase, humanBytes(done), humanBytes(total), done*100/max(total, 1))
	rate := m.rate
	if rate == 0 {
		if el := now.Sub(m.start).Seconds(); el >= 0.5 {
			rate = float64(done) / el
		}
	}
	if rate > 0 {
		s += fmt.Sprintf(", %.1f MB/s", rate/(1<<20))
		if done < total {
			s += ", about " + leftText(time.Duration(float64(total-done)/rate*float64(time.Second))) + " left"
		}
	}
	return s
}

// leftText is a short duration: "25 s", "12 min 5 s", "1 h 5 min".
func leftText(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min %d s", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
}

// nFiles is "1 file" or "N files".
func nFiles(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}
