package tguser

import "testing"

func TestChannelEpisodeIgnoresVolume(t *testing.T) {
	for _, size := range []string{"194.59 GB", "190 MB", "19.80 GiB", "194.59 MiB", "12 TB", "194.59"} {
		title := "逐玉 (2026) 第1季 已完结 4K HDR10 AAC " + size
		if v := channelEpisode(title); v != "" {
			t.Errorf("%s 误识为 %q", title, v)
		}
		if v := channelEpisode("逐玉 S01E03 " + size); v != "S01E03" {
			t.Errorf("%s 干扰了有效集号 %q", size, v)
		}
	}
}
