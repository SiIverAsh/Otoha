package asmr18

import (
	"slices"
	"testing"
)

func TestParseDescriptionChapters(t *testing.T) {
	const stream = "<script>const src='https://cdn3.cloudintech.net/file/RJ123456/a.m3u8';</script>"
	const other = "<script>const src='https://cdn3.cloudintech.net/file/RJ123456/b.m3u8';</script>"
	const single = "<div class='tab_content'>" + stream + "</div>"
	const list = "<div class='entry-content'>00:00 Intro<br>【12:34】Main<br>Ending（１：０２：０３）</div>"
	const embedded = "<div id='chapter'><a data-value='0'>Player cue</a></div>"
	const table = "<div id='post-info'><table><tr><td>00:00</td><td>A</td></tr>" +
		"<tr><td>03:30</td><td>B</td></tr></table></div>"
	const separateTabs = "<div class='tab_content'>" + stream + list +
		"</div><div class='tab_content'>" + other + "</div>"
	chapters := []Chapter{{Title: "Intro"}, {Title: "Main", Start: 754}, {Title: "Ending", Start: 3723}}
	for _, tc := range []struct {
		name string
		body string
		want [][]Chapter
	}{
		{"single stream with page description", single + list, [][]Chapter{chapters}},
		{"table without player tabs", stream + table, [][]Chapter{{{Title: "A"}, {Title: "B", Start: 210}}}},
		{"chapters take precedence", single + embedded + list, [][]Chapter{{{Title: "Player cue"}}}},
		{"external player cues before tab description", "<div class='tab_content'>" + stream + list + "</div>" + embedded, [][]Chapter{{{Title: "Player cue"}}}},
		{"scoped description per stream", separateTabs + embedded, [][]Chapter{chapters, nil}},
		{"unscoped list with two streams", stream + other + list, [][]Chapter{nil, nil}},
		{"two streams in one tab", "<div class='tab_content'>" + stream + other + list + "</div>", [][]Chapter{nil, nil}},
		{"comments outside description", single + "<div id='comments'>" + list + "</div>", [][]Chapter{nil}},
		{"comments inside description", single + "<div id='post-info'><section class='comments-area'>" + list + "</section></div>", [][]Chapter{nil}},
		{"durations", single + "<div id='post-info'>A (04:20)<br>B (08:15)</div>", [][]Chapter{nil}},
		{"overlap", single + "<div id='post-info'>00:00 A<br>04:00 B<br>03:00 C</div>", [][]Chapter{nil}},
		{"time range mixed into list", single + "<div id='post-info'>00:00 A<br>04:00 B<br>06:00–09:00 C</div>", [][]Chapter{nil}},
		{"conflicting lists", single + list + "<div id='post-info'>00:00 A<br>02:00 B</div>", [][]Chapter{nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work, err := Parse(BaseURL+"/allages/rj123456/", "<h1>Work</h1>"+tc.body)
			if err != nil {
				t.Fatal(err)
			}
			if len(work.Tracks) != len(tc.want) {
				t.Fatalf("got %d streams, want %d", len(work.Tracks), len(tc.want))
			}
			for i, track := range work.Tracks {
				if !slices.Equal(track.Chapters, tc.want[i]) {
					t.Errorf("stream %d chapters = %+v, want %+v", i, track.Chapters, tc.want[i])
				}
			}
		})
	}
}
