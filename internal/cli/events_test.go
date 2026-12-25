package cli

import "testing"

func TestDescribeEvent(t *testing.T) {
	for _, c := range []struct{ kind, data, want string }{
		{
			"explosion",
			`{"type":"explosion","pos":{"x":1},"entity":{"type":"minecraft:creeper"},"block":null,"blocks":[
				{"type":"minecraft:oak_planks","x":1,"y":2,"z":3},{"type":"minecraft:dirt","x":1,"y":1,"z":3},{"type":"minecraft:oak_planks","x":2,"y":2,"z":3}]}`,
			"blocks={dirt:1,oak_planks:2} entity={type:creeper}",
		},
		{
			"death",
			`{"drops":[{"item":"minecraft:arrow","count":64,"enchants":{}},{"item":"minecraft:bow","count":1,"enchants":{"minecraft:power":1}},{"item":"minecraft:arrow","count":6,"enchants":{}}]}`,
			"drops={arrow:70,bow:1}",
		},
		{"death", `{"drops":[]}`, "drops={}"},
		{
			"session_start",
			`{"firstJoin":false,"inventory":[{"slot":0,"item":"minecraft:torch","count":64},{"slot":9,"item":"minecraft:torch","count":3}],"effects":[]}`,
			"effects=[] firstJoin=false inventory={torch:67}",
		},
		{
			"mob_target",
			`{"mob":{"type":"minecraft:zombie","id":"0c5b0a52-2b0e-4d0e-9d1c-6c1f6f1f2a11","x":10.5},"distance":10,"reason":"closest_player"}`,
			"distance=10 mob={type:zombie,x:10.5} reason=closest_player",
		},
		{"mark", `{"label":"plan_failed","data":{"id":"g1","goal":"iron"}}`, "data={goal:iron,id:g1} label=plan_failed"},
		{"explosion", `{"blocks":["minecraft:dirt"]}`, "blocks=[dirt]"}, // 知らない形なら、まとめない
		{"block_burn", `{"block":{"type":"minecraft:oak_leaves","x":1}}`, "block={type:oak_leaves,x:1}"},
	} {
		if got := describeEvent(c.kind, []byte(c.data)); got != c.want {
			t.Errorf("%s: %q、期待は %q", c.kind, got, c.want)
		}
	}
}
