package db

import "testing"

func TestFilterBoundProviderIds(t *testing.T) {
	drop := map[uint32]struct{}{8: {}}

	cases := []struct {
		name        string
		raw         string
		want        string
		wantChanged bool
	}{
		{name: "剔除悬空 id 并保持顺序", raw: "[4,2,1,6,7,8,9]", want: "[4,2,1,6,7,9]", wantChanged: true},
		{name: "不含目标 id 时原样返回", raw: "[1,2]", want: "[1,2]", wantChanged: false},
		{name: "空数组", raw: "[]", want: "[]", wantChanged: false},
		{name: "空串", raw: "", want: "", wantChanged: false},
		{name: "剔除后为空", raw: "[8]", want: "[]", wantChanged: true},
		{name: "脏数据原样返回", raw: "not-json", want: "not-json", wantChanged: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := FilterBoundProviderIds(tc.raw, drop)
			if got != tc.want || changed != tc.wantChanged {
				t.Fatalf("FilterBoundProviderIds(%q) = (%q, %v), want (%q, %v)",
					tc.raw, got, changed, tc.want, tc.wantChanged)
			}
		})
	}
}
