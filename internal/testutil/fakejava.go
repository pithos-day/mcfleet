// Package testutil は、本物の Minecraft を使わずに mcfleet 全体を試すための道具をまとめる。
package testutil

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// FakeJava は Java と Minecraft サーバーの代役。
// RCON は本物と同じく「1回の読み取りに1パケット」を前提とし、返答を4096文字ごとに分ける。
func FakeJava(args []string) {
	defines := map[string]string{}
	for _, arg := range args {
		if key, value, ok := strings.Cut(strings.TrimPrefix(arg, "-D"), "="); ok && strings.HasPrefix(arg, "-D") {
			defines[key] = value
		}
	}
	main, noMain := defines["bundlerMainClass"]
	if noMain && main == "" || defines["paperclip.patchonly"] == "true" {
		file, _ := os.OpenFile(filepath.Join(defines["bundlerRepoDir"], "extracted.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		file.WriteString("x")
		return
	}
	fakePaper = slices.ContainsFunc(args, func(arg string) bool { return strings.Contains(arg, "/jars/paper-") })
	newFakeServer(defines).run()
}

type fakeState struct {
	Block     string            `json:"block"`
	GameRules map[string]string `json:"gameRules"`
	Commands  []string          `json:"commands"`
}

type fakeServer struct {
	mu         sync.Mutex
	defines    map[string]string
	properties map[string]string
	state      fakeState
	saving     bool
}

const fakeStatePath = "world/state.json"

func newFakeServer(defines map[string]string) *fakeServer {
	s := &fakeServer{defines: defines, properties: map[string]string{}, saving: true}
	data, _ := os.ReadFile("server.properties")
	for line := range strings.Lines(string(data)) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		s.properties[key] = value
	}
	s.state = fakeState{Block: "air", GameRules: map[string]string{"keep_inventory": "false", "pvp": "true"}}
	return s
}

// fakePaper は、Paper の代役として動いているかどうか。
var fakePaper bool

func fakeLog(format string, args ...any) {
	if fakePaper {
		// 本物は、前の行の色を戻す制御文字を、次の行の先頭に出すことがある
		fmt.Printf("\x1b[m[%s INFO]: %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
		return
	}
	fmt.Printf("[%s] [Server thread/INFO]: %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

// recorder は、log4mc の代役として recorder.json を書く。記録の行は、テストが自分で書く。
func (s *fakeServer) recorder(state string) {
	jars, _ := filepath.Glob("plugins/log4mc*.jar")
	path := s.defines["log4mc.config"]
	if !fakePaper || len(jars) == 0 || path == "" || s.defines["fake.noRecorder"] != "" {
		return
	}
	var config struct{ OutputDir string }
	data, _ := os.ReadFile(path)
	json.Unmarshal(data, &config)
	status, _ := json.Marshal(map[string]any{"schema": 1, "pluginVersion": "0.0.1", "state": state, "updatedAt": time.Now()})
	os.WriteFile(filepath.Join(config.OutputDir, "recorder.json"), status, 0o644)
}

func (s *fakeServer) save() {
	data, _ := json.Marshal(s.state)
	os.WriteFile(fakeStatePath, data, 0o644)
}

func (s *fakeServer) run() {
	fmt.Println("WARNING: 起動直後に混ざる、時刻の付かない行")
	if eula, _ := os.ReadFile("eula.txt"); !strings.Contains(string(eula), "eula=true") {
		fakeLog("You need to agree to the EULA in order to run the server.")
		return
	}
	if s.defines["fake.failStart"] != "" {
		fakeLog("Encountered an unexpected exception")
		os.Exit(1)
	}
	os.MkdirAll("world", 0o755)
	os.WriteFile("world/session.lock", nil, 0o644)
	if _, err := os.Stat("world/level.dat"); err != nil {
		os.WriteFile("world/level.dat", []byte(s.properties["level-seed"]), 0o644)
	}
	if data, err := os.ReadFile(fakeStatePath); err == nil {
		json.Unmarshal(data, &s.state)
	}
	s.recorder("recording")
	delay, _ := strconv.Atoi(s.defines["fake.startDelay"])
	time.Sleep(time.Duration(delay) * time.Millisecond)
	if _, err := net.Listen("tcp", "127.0.0.1:"+s.properties["server-port"]); err != nil {
		os.Exit(1)
	}
	// 本物と同じく、バニラは Done の後に RCON が、Paper は RCON の後に Done が出る
	if !fakePaper {
		fakeLog(`Done (0.123s)! For help, type "help"`)
		time.Sleep(50 * time.Millisecond)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:"+s.properties["rcon.port"])
	if err != nil {
		os.Exit(1)
	}
	fakeLog("RCON running on 127.0.0.1:%s", s.properties["rcon.port"])
	if fakePaper {
		time.Sleep(50 * time.Millisecond)
		fakeLog(`Done (0.123s)! For help, type "help"`)
	}
	if s.defines["fake.crashAfter"] != "" {
		time.AfterFunc(100*time.Millisecond, func() { os.Exit(7) })
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go s.serve(conn)
	}
}

func fakeSend(conn net.Conn, id, kind int32, body string) {
	packet := binary.LittleEndian.AppendUint32(nil, uint32(len(body)+10))
	packet = binary.LittleEndian.AppendUint32(packet, uint32(id))
	packet = binary.LittleEndian.AppendUint32(packet, uint32(kind))
	conn.Write(append(append(packet, body...), 0, 0))
}

func (s *fakeServer) serve(conn net.Conn) {
	defer conn.Close()
	authed := false
	buffer := make([]byte, 1460)
	for {
		n, err := conn.Read(buffer)
		// 2つのパケットがつながって届いたら、本物と同じく接続を切る
		if err != nil || n < 14 || int(binary.LittleEndian.Uint32(buffer)) != n-4 {
			return
		}
		id := int32(binary.LittleEndian.Uint32(buffer[4:]))
		kind := int32(binary.LittleEndian.Uint32(buffer[8:]))
		body := string(buffer[12 : n-2])
		switch {
		case kind == 3:
			authed = body == s.properties["rcon.password"]
			if !authed {
				id = -1
			}
			fakeSend(conn, id, 2, "")
		case kind != 2:
			fakeSend(conn, id, 0, fmt.Sprintf("Unknown request %x", kind))
		case !authed:
			fakeSend(conn, -1, 2, "")
		default:
			SendSplit(conn, id, s.command(body))
		}
	}
}

// SendSplit は、本物と同じく4096文字（UTF-16 の単位）ごとに分けて返答する。
func SendSplit(conn net.Conn, id int32, reply string) {
	units := utf16.Encode([]rune(reply))
	for {
		n := min(len(units), 4096)
		fakeSend(conn, id, 0, string(utf16.Decode(units[:n])))
		if units = units[n:]; len(units) == 0 {
			return
		}
	}
}

func (s *fakeServer) command(line string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	name, rest, _ := strings.Cut(line, " ")
	switch name {
	case "list":
		return "There are 2 of a max of 20 players online: Kai, Sora"
	case "say":
		fakeLog("[Not Secure] [Rcon] %s", rest)
		return ""
	case "log":
		fakeLog("%s", rest)
		return "ok"
	case "seed":
		seed, _ := os.ReadFile("world/level.dat")
		return fmt.Sprintf("Seed: [%s]", seed)
	case "big":
		n, _ := strconv.Atoi(rest)
		return strings.Repeat("あ", n)
	case "sleep":
		ms, _ := strconv.Atoi(rest)
		time.Sleep(time.Duration(ms) * time.Millisecond)
		return "slept"
	case "setblock":
		s.state.Block = rest
		return "Changed the block"
	case "getblock":
		return s.state.Block
	case "issaving":
		return strconv.FormatBool(s.saving)
	case "init":
		s.state.Commands = append(s.state.Commands, rest)
		return "ok"
	case "plugins":
		jars, _ := filepath.Glob("plugins/*.jar")
		return "§a" + strings.Join(jars, ",")
	case "history":
		return strings.Join(s.state.Commands, ",")
	case "save-off", "save-on":
		s.saving = name == "save-on"
		return "Automatic saving is now changed"
	case "save-all":
		if s.defines["fake.failSave"] != "" {
			return "Unable to save the game (is there enough disk space?)"
		}
		s.save()
		return "Saved the game"
	case "gamerule":
		return s.gameRule(rest)
	case "crash":
		fakeLog("Encountered an unexpected exception")
		os.Exit(3)
	case "stop":
		if s.defines["fake.ignoreStop"] == "" {
			time.AfterFunc(50*time.Millisecond, func() {
				if fakePaper {
					fakeLog("Stopping server")
				} else {
					fakeLog("Stopping the server")
				}
				s.save()
				s.recorder("closed")
				os.Exit(0)
			})
		}
		return "Stopping the server"
	}
	return "Unknown or incomplete command. See below for error" + name + "<--[HERE]"
}

func (s *fakeServer) gameRule(rest string) string {
	rule, value, set := strings.Cut(rest, " ")
	current, known := s.state.GameRules[rule]
	switch {
	case !known:
		return "Incorrect argument for commandgamerule " + rule + "<--[HERE]"
	case !set:
		return fmt.Sprintf("Game rule %s is currently set to %s", rule, current)
	case value == current:
		return fmt.Sprintf("Game rule %s is already set to %s", rule, value)
	}
	s.state.GameRules[rule] = value
	return fmt.Sprintf("Game rule %s is now set to %s", rule, value)
}
