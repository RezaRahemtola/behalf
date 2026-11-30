package a2a

import (
	"strconv"
	"strings"
	"testing"

	"gno.land/p/nt/uassert/v0"
)

const testPkg = "gno.land/r/test/agent"

func has(t *testing.T, s, sub string) {
	t.Helper()
	uassert.True(t, strings.Contains(s, sub), s)
}

func TestMarkdownEscape(t *testing.T) {
	uassert.Equal(t, `\[x\]\(javascript\:1\) \<b\> \| \`+"`c\\` \\*a\\_ b", Escape("[x](javascript:1)\n<b> | `c` *a_\tb"))
	uassert.Equal(t, "abc 123", Escape("abc 123\x00"))
}

func TestRecent(t *testing.T) {
	s := NewStore()
	uassert.Equal(t, 0, len(s.Recent(10)))
	for i := 0; i < 12; i++ {
		s.Submit("id-"+strconv.Itoa(i), "c", "p", "s", "", "", "", 0, int64(i))
	}
	r := s.Recent(10)
	uassert.Equal(t, 10, len(r))
	uassert.Equal(t, "id-11", r[0].ID)
	uassert.Equal(t, "id-2", r[9].ID)
	uassert.Equal(t, 0, len(s.Recent(0)))
	uassert.Equal(t, 12, s.Size())
}

func TestRecentMarkdown(t *testing.T) {
	s := NewStore()
	has(t, s.RecentMarkdown(testPkg, 10), "None yet.")
	s.Submit("a](x)", "g1client", "p", "echo", "", "", "", 0, 0)
	s.Submit("t2", "g1client", "p", "echo", "", "", "", 0, 0)
	s.Move("t2", StateCompleted, "done", 60)
	md := s.RecentMarkdown(testPkg, 1)
	has(t, md, "| [t2](/r/test/agent:task/t2) | echo | completed | g1client | 1970-01-01 00:01 UTC |")
	has(t, md, "Showing the 1 newest of 2 tasks.")
	has(t, s.RecentMarkdown(testPkg, 10), "[a\\]\\(x\\)](/r/test/agent:task/a%5D%28x%29)")
}

func TestTaskMarkdown(t *testing.T) {
	s := NewStore()
	s.Submit("t1", "g1client", "p", "echo", "ctx", "h1", "", 0, 0)
	s.Move("t1", StateWorking, "working", 1)
	s.SetArtifact("t1", "h2", "data:text/plain,<img src=x>\n# hi")
	s.Move("t1", StateCompleted, "done", 2)
	task, _ := s.Get("t1")
	md := task.Markdown(testPkg)
	has(t, md, "# Task t1")
	has(t, md, "| state | **completed** |")
	has(t, md, "| context | ctx |")
	has(t, md, "| result | data\\:text\\/plain\\,\\<img src\\=x\\> \\# hi |")
	has(t, md, "| 1970-01-01 00:00 UTC | working | working |")
	has(t, md, "[All tasks](/r/test/agent)")
	uassert.False(t, strings.Contains(strings.ReplaceAll(md, "\\<", ""), "<"))
}

func TestCardMarkdown(t *testing.T) {
	c := Card{Name: "echo", Description: "Says *hi*", URL: testPkg, Skills: []Skill{{ID: "echo", Name: "Echo", Description: "d", Tags: []string{"a", "b"}}}}
	md := c.Markdown()
	has(t, md, "# echo")
	has(t, md, "Says \\*hi\\*")
	has(t, md, "- **Echo** (`echo`): d *a\\, b*")
	has(t, md, "[SubmitTask echo](/r/test/agent$help&func=SubmitTask&skillID=echo)")
	has(t, md, "[GetTaskStatus](/r/test/agent$help&func=GetTaskStatus)")
	has(t, md, "`/agents/echo/`")
	c.URL = "https://example.com"
	uassert.False(t, strings.Contains(c.Markdown(), "How to call"))
}

func TestGNOT(t *testing.T) {
	uassert.Equal(t, "0", GNOT(0))
	uassert.Equal(t, "1", GNOT(1000000))
	uassert.Equal(t, "6", GNOT(6000000))
	uassert.Equal(t, "1.5", GNOT(1500000))
	uassert.Equal(t, "0.1", GNOT(100000))
	uassert.Equal(t, "0.000001", GNOT(1))
	uassert.Equal(t, "-2.05", GNOT(-2050000))
}
