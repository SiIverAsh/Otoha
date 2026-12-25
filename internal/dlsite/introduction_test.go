package dlsite

import (
	"errors"
	"slices"
	"testing"
)

func TestIntroductionReadsVerifiedEditionAndTrustedImages(t *testing.T) {
	const page = `<link rel=canonical href="https://www.dlsite.com/home/announce/=/product_id/RJ123456.html">
	<section class="c-productContent"><h3>物語</h3><p>朝<strong>日</strong><br>
	晴天<br><br>海</p><script>ignored()</script>
	<picture><source type="image/webp" data-srcset="//example.com/a.webp 1x, //img.dlsite.jp/a.webp 2x">
	<img data-src="//img.dlsite.jp/a.png" alt=" 朝 "></picture>
	<img src="http://img.dlsite.jp/blocked.jpg"><img src="https://user@img.dlsite.jp/private">
	<img src="//img.dlsite.jp:9443/test.png"><img src="//img.dlsite.jp.example.test/test.png">
	<div>雨<img src="//img.dlsite.jp/b.png">空</div></section>
	<section class="c-productContent"><h2>Tracks</h2>
	<ul class="c-productContent__trackList"><li>ignored</li></ul></section>`
	got, err := parseIntroduction([]byte(page), "RJ123456")
	if err != nil {
		t.Fatal(err)
	}
	want := []IntroductionBlock{
		{Kind: "heading", Text: "物語"}, {Kind: "paragraph", Text: "朝日\n晴天\n\n海"},
		{Kind: "image", Text: "朝", URL: "https://img.dlsite.jp/a.webp", Fallback: "https://img.dlsite.jp/a.png"},
		{Kind: "paragraph", Text: "雨"}, {Kind: "image", URL: "https://img.dlsite.jp/b.png"}, {Kind: "paragraph", Text: "空"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("unexpected introduction: %#v", got)
	}
}

func TestIntroductionRejectsConflictingOrMissingIdentity(t *testing.T) {
	const sku = `<script type="application/ld+json">{"@type":"Product","sku":"BJ123456"}</script>`
	const body = `<div class="work_parts_area"><p>風 &amp; 波</p></div>`
	for _, header := range []string{
		"", `<link rel="canonical" href="https://example.com/books/work/=/product_id/BJ123456.html">`,
		sku + `<meta property="og:url" content="https://dlsite.com/books/work/=/product_id/BJ123457.html">`,
		sku + `<script type="application/ld+json">{</script>`,
	} {
		if _, err := parseIntroduction([]byte(header+body), "BJ123456"); !errors.Is(err, ErrWorkNotFound) {
			t.Errorf("unexpected match %q: %v", header, err)
		}
	}
	got, err := parseIntroduction([]byte(sku+body), "BJ123456")
	if err != nil || len(got) != 1 || got[0].Text != "風 & 波" {
		t.Fatalf("legacy content = %#v, %v", got, err)
	}
}

func TestParseSeriesPageExcludesRecommendationsAndDuplicates(t *testing.T) {
	const page = `<li data-component="search-result-item" data-list_item_product_id="RJ000003"></li>
	<ul id="search_result_img_box">
	<li data-component="search-result-item" data-list_item_product_id="rj000001"></li>
	<li data-component="search-result-item" data-list_item_product_id="RJ000001"></li>
	<li data-component="search-result-item" data-list_item_product_id="RJ000002"></li>
	</ul>
	<div class="global_pagination"><div class="page_no"><a data-value="2">next</a></div></div>`
	result, err := parseSeriesPage([]byte(page), 1)
	if err != nil || !result.HasMore || !slices.Equal(result.Worknos, []string{"RJ000001", "RJ000002"}) {
		t.Fatalf("series page = %#v, %v", result, err)
	}
	if _, err := parseSeriesPage([]byte("<html></html>"), 1); err == nil {
		t.Error("accepted an inaccessible result page")
	}
}
