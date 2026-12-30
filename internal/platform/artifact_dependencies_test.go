package platform

import (
	"slices"
	"testing"
)

func TestArtifactLoadedResources(t *testing.T) {
	tests := []struct {
		entry, from, body string
		want              []string
	}{
		{"site/index.html", "site/index.html", `
            <link rel="canonical" href="original.json">
            <link href="alternate.json" rel="alternate">
            <link rel="stylesheet" href="style.json">
            <link href="assets/site.css?v=2" rel="StyleSheet">
            <script type="application/json">fetch("text.json")</script>
            <script type="text/template" src="template.js"></script>
            <script src="external.json"></script>
            <script type="module" src="assets/app.js">fetch('unused.json')</script>
            <template><img src="unused.webp"></template>
            <img src="invalid.json" srcset="bad.json 2x, img.png 1x">
            <a href="secret.json">忽略</a>
            <script>fetch('app.json')</script>
            <!-- <img src="other.png"> -->
            <video poster="poster.webp" src="data.json"></video>
            <audio src="track.wav"></audio>
        `, []string{"site/assets/site.css", "site/assets/app.js", "site/img.png", "site/app.json", "site/poster.webp", "site/track.wav"}},
		{"site/index.html", "site/assets/app.js", "const sample = `fetch('hidden.json')`;\n" + `
            const text = "fetch('other.json')";
            // fetch('comment.json')
            /* fetch('also-comment.json') */
            fetch('formula.json' + '.tmp');
            import {step} from './step.js';
            import('./later.mjs');
            fetch('./assets/data/orders.json');
            fetch('../elsewhere.json');
            fetch('./.hidden/data.json');
            fetch('./credentials.json');
            fetch('secret.json');
            fetch('./client-secrets.local.json');
            fetch('api_token.json');
            fetch('%2e%2e/internal.json');
            fetch('https://example.org/meta.json');
            new URL('./local.png',import.meta.url)
        `, []string{"site/assets/step.js", "site/assets/later.mjs", "site/assets/data/orders.json", "site/assets/local.png"}},
		{"index.html", "assets/site.css", `
            /* url(ignored.png) */
            @import "palette.css";
            .title{content:"url(skipped.png)";background:url("../a.png")}
            .bad{background:url("orders.json")}
            @font-face{src:url(./text.woff2)}
        `, []string{"assets/palette.css", "a.png", "assets/text.woff2"}},
		{"docs/guide.mkd", "docs/guide.mkd", "![图示](photo.jpg)", []string{"docs/photo.jpg"}},
		{"guide.MDOWN", "guide.MDOWN", "![图示](photo.jpg)", []string{"photo.jpg"}},
		{"guide.mdx", "guide.mdx", "![图示](photo.jpg)", []string{"photo.jpg"}},
		{"guide.md", "guide.md", "![展示](visible.png)\n\n```md\n![示例](demo.png)\n```\n~~~js\n![示例](demo2.png)\n~~~\n\n    ![缩进](no.png)\n\n`![代码](inline.png)`\n\n<!-- ![注释](note.png) -->\n\\![转义](escaped.png)\n![真实](chart.jpg)", []string{"visible.png", "chart.jpg"}},
		{"private/.env.local", "private/.env.local", `<img src="photo.jpg">`, nil},
		{"data.json", "app.js", `fetch("secret.json")`, nil},
	}
	for _, test := range tests {
		t.Run(test.from, func(t *testing.T) {
			got := artifactDependencies(test.entry, test.from, []byte(test.body))
			if !slices.Equal(got, test.want) {
				t.Errorf("关联资源 %q，应为 %q", got, test.want)
			}
		})
	}
}

func TestArtifactDeliveryPaths(t *testing.T) {
	for _, test := range []struct {
		name, request          string
		ignored, task, visible bool
	}{
		{"dist/index.html", "制作网页", false, false, true},
		{"client/build/report.pdf", "交付 client/build/ 中的文件", true, false, true},
		{"build/app.map", "构建网站", false, false, false},
		{"dist/app.map", "交付 dist/ 中的源码映射", false, false, true},
		{"owner-abc/dist/app.map", "准备调研和网页原型", false, true, true},
		{"dist/.env.json", "交付 dist/", false, false, false},
		{"dist/.aws/config", "交付 dist/", false, false, false},
		{"dist/credentials.json", "交付 dist/", false, false, false},
		{"dist/ignore.json", "制作网页", true, false, false},
	} {
		if got := captureArtifactPath(test.name, test.request, test.ignored, test.task, "add"); got != test.visible {
			t.Errorf("错误收录 %q 意图 %q，实际 %v", test.name, test.request, got)
		}
	}
}
