// Package download は、配布サイトからの取得と、取得したものの検証を行う。
package download

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/pithos-day/mcfleet/internal/sys"
)

const userAgent = "minecraft-server-manager/1.0"

var ErrNotFound = errors.New("見つかりません（HTTP 404）")

// File は、取得するファイルと、それを確かめるための値。
type File struct {
	URL  string
	Size int64
	Hash string // 16進数
	// Algorithm は Hash の種類。
	Algorithm string
}

const (
	SHA1   = "SHA-1"
	SHA256 = "SHA-256"
)

func get(ctx context.Context, url string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", userAgent)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("接続できません: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		if response.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%s: %w", url, ErrNotFound)
		}
		return nil, fmt.Errorf("%s を取得できません（HTTP %d）", url, response.StatusCode)
	}
	return response, nil
}

// JSON は、JSON を取得して value に読む。
func JSON(ctx context.Context, url string, value any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	response, err := get(ctx, url)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if err := json.NewDecoder(response.Body).Decode(value); err != nil {
		return fmt.Errorf("%s を読めません: %w", url, err)
	}
	return nil
}

// Fetch は、大きさとハッシュ値を確かめ終わるまで、path には何も置かない。
func Fetch(ctx context.Context, source File, path string) (err error) {
	response, err := get(ctx, source.URL)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	temp := sys.TempSibling(path)
	file, err := os.Create(temp)
	if err != nil {
		return err
	}
	defer func() {
		file.Close()
		if err != nil {
			os.Remove(temp)
		}
	}()
	hash := sha1.New()
	if source.Algorithm == SHA256 {
		hash = sha256.New()
	}
	size, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(response.Body, source.Size+1)) // 期待より大きければ、読み切らずに失敗させる
	if err != nil {
		return fmt.Errorf("%s のダウンロードが途中で切れました: %w", source.URL, err)
	}
	if size != source.Size {
		return fmt.Errorf("%s の大きさが違います（期待 %d バイト）", source.URL, source.Size)
	}
	if sum := hex.EncodeToString(hash.Sum(nil)); sum != source.Hash {
		return fmt.Errorf("%s の %s が違います（期待 %s、実際 %s）", source.URL, source.Algorithm, source.Hash, sum)
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return os.Rename(temp, path)
}
