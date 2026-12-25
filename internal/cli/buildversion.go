package cli

import (
	"runtime/debug"
	"strings"
)

// archiveVersion は、git archive（GitHub の tarball と zip も同じ）で取り出したソースでは、
// Git が v0.1.0 や v0.1.0-3-g1234567 のような値に置き換える。.gitattributes の export-subst で指定している。
const archiveVersion = "$Format:%(describe:tags)$"

// buildVersion は、mcfleet 自身の版を返す。リリースのたびに書き換える必要はない。
func buildVersion() string {
	embedded := ""
	if info, ok := debug.ReadBuildInfo(); ok {
		embedded = info.Main.Version // go が、ビルドのときに Git のタグから決める
	}
	return chooseVersion(archiveVersion, embedded)
}

// chooseVersion は、tarball に書き込まれた版を優先する。
// tarball を別の Git リポジトリの中で展開すると、go は、その無関係なリポジトリの版を埋め込むことがあるため。
func chooseVersion(archive, embedded string) string {
	for _, version := range []string{archive, embedded} {
		if version != "" && version != "(devel)" && !strings.HasPrefix(version, "$Format") {
			return strings.TrimPrefix(version, "v")
		}
	}
	return "（版の情報なし）"
}
