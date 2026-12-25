package server

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/pithos-day/mcfleet/internal/sys"
)

// archiveFile は、archives/<サーバー名>-<ID>/server.json の中身。起動回の記録は、隣の runs/ にある。
type archiveFile struct {
	Record
	Name string `json:"name"`
}

// ArchiveRuns は、起動回の記録を、サーバーを削除しても残る場所に移し、その件数を返す。
// 途中で失敗したときは、もう一度呼べば残りを移す。
func (s Server) ArchiveRuns() (int, error) {
	ids, err := s.RunIDs()
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	latest, err := Load(s.Name)
	if err != nil {
		return 0, err
	}
	latest.RCONPassword = "" // もう使わない
	archived := Server{Record: latest.Record, Name: s.Name, dir: filepath.Join(sys.ArchivesDir(), s.Name+"-"+s.ID)}
	if err := os.MkdirAll(archived.RunsDir(), 0o755); err != nil {
		return 0, err
	}
	file := archiveFile{archived.Record, archived.Name}
	if err := sys.WriteJSON(filepath.Join(archived.Dir(), "server.json"), file, 0o644); err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := os.Rename(s.RunDir(id), archived.RunDir(id)); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// loadArchived は、削除したサーバーのうち、記録を残したものを返す。
func loadArchived() ([]Server, error) {
	names, err := sys.ListDirs(sys.ArchivesDir())
	if err != nil {
		return nil, err
	}
	var servers []Server
	for _, name := range names {
		dir := filepath.Join(sys.ArchivesDir(), name)
		var file archiveFile
		err := sys.ReadJSON(filepath.Join(dir, "server.json"), &file)
		if errors.Is(err, fs.ErrNotExist) {
			continue // フォルダを作った直後で、まだ何も移していない
		}
		if err != nil {
			return nil, err
		}
		servers = append(servers, Server{Record: file.Record, Name: file.Name, dir: dir})
	}
	return servers, nil
}

// LoadRecorded は、記録を見られるサーバーを返す。削除したサーバーのうち、記録を残したものも含む。
// 記録を移す途中で落ちると、同じ ID が両方にある。今あるサーバーの名前とタグを優先できるよう、後に並べる。
func LoadRecorded() ([]Server, error) {
	archived, err := loadArchived()
	if err != nil {
		return nil, err
	}
	servers, err := LoadAll()
	return append(archived, servers...), err
}
