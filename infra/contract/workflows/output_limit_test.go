package workflows

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// 這個檔案測試 skip_steps_behavior_test.go 的 limitedBuffer (有容量上限的輸出收集器)，只處理文字與計數，不執行任何外部程式，所以在所有平台都能跑。
// runCommand 真的停止一直輸出的指令、並回報 errOutputTooLarge 的測試要執行 bash 與 yes，只在 unix 跑，放在 process_group_unix_test.go。

// TestLimitedBufferKeepsOnlyTheFirstLimitBytes 確認 limitedBuffer 的上限判斷：
// 剛好等於上限不算超過，多一個位元組就算超過；超過之後只保留最前面 limit 個位元組；
// onExceed 在第一次超過時呼叫一次，之後再寫也不會重複呼叫；Write 一律回報全部寫入成功 (os/exec 的複製 goroutine 才會繼續把管線讀完)。
func TestLimitedBufferKeepsOnlyTheFirstLimitBytes(t *testing.T) {
	// limit 是這個測試用的上限，小一點方便列出每個位元組
	const limit = 10

	// cases 是各種寫入的順序與預期的結果
	cases := []struct {
		// name 是子測試名稱。
		name string
		// writes 是依序寫入的內容。
		writes []string
		// wantData 是寫完之後預期保留的內容。
		wantData string
		// wantExceeded 是寫完之後預期有沒有超過上限。
		wantExceeded bool
		// wantExceedCalls 是寫完之後預期 onExceed 被呼叫的次數。
		wantExceedCalls int32
	}{
		{name: "empty", writes: nil, wantData: ""},
		{name: "empty-write", writes: []string{""}, wantData: ""},
		{name: "below-limit", writes: []string{"abcde"}, wantData: "abcde"},
		{name: "exactly-limit-in-one-write", writes: []string{"abcdefghij"}, wantData: "abcdefghij"},
		{name: "exactly-limit-in-two-writes", writes: []string{"abcdef", "ghij"}, wantData: "abcdefghij"},
		{name: "empty-write-at-limit", writes: []string{"abcdefghij", ""}, wantData: "abcdefghij"},
		{name: "one-byte-over-in-one-write", writes: []string{"abcdefghijk"}, wantData: "abcdefghij", wantExceeded: true, wantExceedCalls: 1},
		{name: "one-byte-over-in-two-writes", writes: []string{"abcdefghij", "k"}, wantData: "abcdefghij", wantExceeded: true, wantExceedCalls: 1},
		{name: "straddles-the-limit", writes: []string{"abcdefgh", "ijklmn"}, wantData: "abcdefghij", wantExceeded: true, wantExceedCalls: 1},
		{name: "far-over-in-one-write", writes: []string{strings.Repeat("x", 1000)}, wantData: strings.Repeat("x", limit), wantExceeded: true, wantExceedCalls: 1},
		{name: "keeps-quiet-after-exceeding", writes: []string{"abcdefghijk", "lmn", "opq"}, wantData: "abcdefghij", wantExceeded: true, wantExceedCalls: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// exceedCalls 是 onExceed 被呼叫的次數
			var exceedCalls atomic.Int32
			buffer := &limitedBuffer{limit: limit, onExceed: func() { exceedCalls.Add(1) }}

			for _, content := range c.writes {
				written, err := buffer.Write([]byte(content))
				if written != len(content) || err != nil {
					t.Fatalf("Write(%q) 必須回報全部寫入成功 (%d, nil)，實際是 (%d, %v)", content, len(content), written, err)
				}
			}

			if got := buffer.String(); got != c.wantData {
				t.Errorf("保留的內容預期是 %q，實際是 %q", c.wantData, got)
			}
			if got := buffer.Exceeded(); got != c.wantExceeded {
				t.Errorf("Exceeded 預期是 %v，實際是 %v", c.wantExceeded, got)
			}
			if got := exceedCalls.Load(); got != c.wantExceedCalls {
				t.Errorf("onExceed 預期被呼叫 %d 次，實際是 %d 次", c.wantExceedCalls, got)
			}
		})
	}
}

// TestLimitedBufferWithoutCapacity 確認上限是 0 (或負數) 時一個位元組都不收：沒有內容時不算超過，一有內容就算超過，而且不會因為負的剩餘空間而 panic。
func TestLimitedBufferWithoutCapacity(t *testing.T) {
	for _, limit := range []int{0, -1} {
		buffer := &limitedBuffer{limit: limit}

		if _, err := buffer.Write(nil); err != nil || buffer.Exceeded() {
			t.Fatalf("上限 %d：沒有內容時不能算超過，實際 Exceeded 是 %v (錯誤：%v)", limit, buffer.Exceeded(), err)
		}
		// 沒有設定 onExceed 也不能 panic
		if written, err := buffer.Write([]byte("a")); written != 1 || err != nil {
			t.Fatalf("上限 %d：Write 必須回報全部寫入成功 (1, nil)，實際是 (%d, %v)", limit, written, err)
		}
		if !buffer.Exceeded() || buffer.String() != "" {
			t.Errorf("上限 %d：有內容時必須算超過而且什麼都不保留，實際 Exceeded 是 %v、內容是 %q", limit, buffer.Exceeded(), buffer.String())
		}
	}
}

// TestLimitedBufferConcurrentWrites 確認多個 goroutine 同時寫入同一個 limitedBuffer 是安全的 (用 go test -race 才看得出資料競爭)：
// 不論寫入的順序，保留的內容剛好是上限的長度、狀態是已超過，而且 onExceed 只呼叫一次。
func TestLimitedBufferConcurrentWrites(t *testing.T) {
	const (
		// limit 是這個測試用的上限
		limit = 1000
		// writers 是同時寫入的 goroutine 數量
		writers = 8
		// writesPerWriter 是每個 goroutine 寫入的次數
		writesPerWriter = 100
		// chunkSize 是每次寫入的位元組數；總量 8 * 100 * 10 遠大於上限
		chunkSize = 10
	)
	// exceedCalls 是 onExceed 被呼叫的次數
	var exceedCalls atomic.Int32
	buffer := &limitedBuffer{limit: limit, onExceed: func() { exceedCalls.Add(1) }}
	chunk := []byte(strings.Repeat("x", chunkSize))

	// wg 等所有寫入的 goroutine 結束
	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range writesPerWriter {
				if written, err := buffer.Write(chunk); written != len(chunk) || err != nil {
					t.Errorf("Write 必須回報全部寫入成功 (%d, nil)，實際是 (%d, %v)", len(chunk), written, err)
					return
				}
			}
		}()
	}
	wg.Wait()

	if got := len(buffer.String()); got != limit {
		t.Errorf("保留的內容長度預期是上限 %d，實際是 %d", limit, got)
	}
	if !buffer.Exceeded() {
		t.Error("寫入的總量遠大於上限，Exceeded 必須是 true")
	}
	if got := exceedCalls.Load(); got != 1 {
		t.Errorf("onExceed 預期只被呼叫 1 次，實際是 %d 次", got)
	}
}
