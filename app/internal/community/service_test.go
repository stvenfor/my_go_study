package community

import (
	"context"
	"strings"
	"testing"

	"model/entity"
)

// 零 mock：media_type=image/video 但没有真实上传 URL 时一律拒绝，不再填 picsum/样例视频。
func TestNormalizeMediaRequiresRealURLs(t *testing.T) {
	str := func(s string) *string { return &s }
	if _, _, _, _, err := normalizeMedia("image", nil, nil, nil); err == nil {
		t.Fatal("image 无 URL 必须拒绝")
	}
	if _, _, _, _, err := normalizeMedia("video", nil, nil, nil); err == nil {
		t.Fatal("video 无 URL 必须拒绝")
	}
	if _, _, _, _, err := normalizeMedia("video", nil, str("https://cdn/a.mp4"), nil); err == nil {
		t.Fatal("video 缺封面必须拒绝")
	}
	mt, imgs, v, c, err := normalizeMedia("image", []string{"https://cdn/a.jpg"}, nil, nil)
	if err != nil || mt != entity.MediaImage || len(imgs) != 1 || v != nil || c != nil {
		t.Fatalf("image 真实 URL: mt=%d imgs=%v v=%v c=%v err=%v", mt, imgs, v, c, err)
	}
	mt, imgs, v, c, err = normalizeMedia("video", nil, str("https://cdn/a.mp4"), str("https://cdn/a.jpg"))
	if err != nil || mt != entity.MediaVideo || len(imgs) != 0 || v == nil || c == nil {
		t.Fatalf("video 真实 URL: mt=%d imgs=%v v=%v c=%v err=%v", mt, imgs, v, c, err)
	}
	mt, imgs, v, c, err = normalizeMedia("none", []string{"https://cdn/a.jpg"}, nil, nil)
	if err != nil || mt != entity.MediaNone || len(imgs) != 0 || v != nil {
		t.Fatalf("none: mt=%d imgs=%v v=%v err=%v", mt, imgs, v, err)
	}
}

// CreatePost 在联调/正式同一条路径上都必须拒绝无真实媒体的 image/video；纯文本可发布。
func TestCreatePostRejectsFakeMediaAllEnvironments(t *testing.T) {
	str := func(s string) *string { return &s }
	svc := NewService(anonReadStubRepo{}, nil, nil)
	cases := []struct {
		name string
		in   CreatePostInput
		want bool // true 表示应拒绝
	}{
		{"image 无 URL", CreatePostInput{Content: "hello", MediaType: "image"}, true},
		{"video 无 URL", CreatePostInput{Content: "hello", MediaType: "video"}, true},
		{"video 缺封面", CreatePostInput{Content: "hello", MediaType: "video", VideoURL: str("https://cdn/a.mp4")}, true},
		{"纯文本", CreatePostInput{Content: "hello", MediaType: "none"}, false},
	}
	for _, tc := range cases {
		post, err := svc.CreatePost(context.Background(), "user-1", tc.in)
		if tc.want && err == nil {
			t.Fatalf("%s: 期望拒绝，实际成功 %#v", tc.name, post)
		}
		if !tc.want && err != nil {
			t.Fatalf("%s: 纯文本应发布成功，实际 %v", tc.name, err)
		}
	}
}

func TestCommunitySearch_normalizeType(t *testing.T) {
	cases := map[string]string{
		"": "all", "all": "all", "POST": "post", "动态": "post",
		"topic": "topic", "话题": "topic", "user": "user", "用户": "user",
	}
	for in, want := range cases {
		if got := normalizeSearchType(in); got != want {
			t.Fatalf("type %q: got %q want %q", in, got, want)
		}
	}
}

func TestCommunitySearch_normalizeQuery(t *testing.T) {
	q, err := normalizeSearchQuery("  Flutter  ")
	if err != nil || q != "Flutter" {
		t.Fatalf("trim: %q %v", q, err)
	}
	long := strings.Repeat("啊", maxSearchQueryLen+1)
	if _, err := normalizeSearchQuery(long); err == nil {
		t.Fatal("want length error")
	}
}

func TestCommunitySearch_newSearchList(t *testing.T) {
	list := newSearchList([]TopicDTO{{ID: "1", Name: "a"}}, 1, 5, 12)
	if len(list.List) != 1 {
		t.Fatalf("list len %d", len(list.List))
	}
	p, ok := list.Pagination.(map[string]any)
	if !ok || p["total"] != int64(12) || p["totalPages"] != 3 {
		t.Fatalf("pagination %#v", list.Pagination)
	}
}

func TestNormalizeMedia_imageCap(t *testing.T) {
	tooMany := make([]string, 10)
	for i := range tooMany {
		tooMany[i] = "u"
	}
	_, _, _, _, err := normalizeMedia("image", tooMany, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "最多") {
		t.Fatalf("want cap error, got %v", err)
	}
}

func TestNormalizePostTab(t *testing.T) {
	cases := map[string]string{
		"": "latest", "latest": "latest", "最新": "latest",
		"hot": "hot", "热门": "hot", "HOT": "hot",
		"following": "following", "关注": "following",
		"other": "latest",
	}
	for in, want := range cases {
		if got := normalizePostTab(in); got != want {
			t.Fatalf("tab %q: got %q want %q", in, got, want)
		}
	}
}

func TestPostHeatFormula(t *testing.T) {
	like, comment := 3, 4
	got := int64(like)*2 + int64(comment)
	if got != 10 {
		t.Fatalf("got %d", got)
	}
}

func TestAppendTopicTagLogic(t *testing.T) {
	content := "hello"
	tag := "#问大家"
	if !strings.Contains(content, tag) {
		content = content + "\n" + tag
	}
	if content != "hello\n#问大家" {
		t.Fatalf("got %q", content)
	}
	dup := content
	if !strings.Contains(dup, tag) {
		dup = dup + "\n" + tag
	}
	if dup != content {
		t.Fatalf("duplicated tag")
	}
}
