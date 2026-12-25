package cli

import "testing"

func TestChooseVersion(t *testing.T) {
	const raw = "$Format:%(describe:tags)$" // git archive を通していないソース
	for _, c := range []struct{ name, archive, embedded, want string }{
		{"tarball", "v0.2.0", "(devel)", "0.2.0"},
		{"タグの後の tarball", "v0.2.0-3-g1234567", "", "0.2.0-3-g1234567"},
		{"別のリポジトリの中の tarball", "v0.2.0", "v9.9.9", "0.2.0"},
		{"git clone", raw, "v0.2.0", "0.2.0"},
		{"情報なし", raw, "(devel)", "（版の情報なし）"},
		{"タグのない履歴", "", "", "（版の情報なし）"},
	} {
		if got := chooseVersion(c.archive, c.embedded); got != c.want {
			t.Errorf("%s = %q、期待は %q", c.name, got, c.want)
		}
	}
}
