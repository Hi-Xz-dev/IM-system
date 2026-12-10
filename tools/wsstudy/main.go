package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const messages = 800
const host = "127.0.0.1:8081"

var httpClient = &http.Client{Timeout: 10 * time.Second}

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func api(method, path, token string, input any, output any) {
	body, err := json.Marshal(input)
	check(err)
	req, err := http.NewRequest(method, "http://"+host+path, bytes.NewReader(body))
	check(err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := httpClient.Do(req)
	check(err)
	defer resp.Body.Close()
	var reply struct {
		Code int
		Msg  string
		Data json.RawMessage
	}
	check(json.NewDecoder(resp.Body).Decode(&reply))
	if reply.Code != 0 || resp.StatusCode >= 300 {
		panic(path + " " + reply.Msg)
	}
	if output != nil {
		check(json.Unmarshal(reply.Data, output))
	}
}

type result struct {
	lat        []float64
	duplicates int
	ids        map[string]bool
	seq        map[int]bool
	end        bool
	err        error
}

func read(c *websocket.Conn, done chan<- result) {
	r := result{ids: map[string]bool{}, seq: map[int]bool{}}
	defer func() { done <- r }()
	for {
		_, buf, err := c.ReadMessage()
		at := time.Now()
		if err != nil {
			r.err = err
			return
		}
		var m struct{ Type, Content, ID string }
		if json.Unmarshal(buf, &m) != nil || m.Type != "room" {
			continue
		}
		if m.Content == "study-end" {
			r.end = true
			return
		}
		p := strings.SplitN(m.Content, "/", 4)
		if len(p) != 4 || p[0] != "study" {
			continue
		}
		i, err := strconv.Atoi(p[1])
		check(err)
		ts, err := strconv.ParseInt(p[2], 10, 64)
		check(err)
		if i < 0 || i >= messages || m.ID == "" {
			panic("invalid sequence or ID")
		}
		if r.ids[m.ID] || r.seq[i] {
			r.duplicates++
			continue
		}
		r.ids[m.ID] = true
		r.seq[i] = true
		r.lat = append(r.lat, float64(at.UnixNano()-ts)/1e6)
	}
}

func main() {
	size := flag.Int("clients", 100, "total room connections, including sender")
	flag.Parse()
	if *size < 3 || flag.NArg() != 0 {
		log.Fatal("expected -clients N with N >= 3")
	}
	failed := false
	for _, slow := range []bool{false, true} {
		if !runRound(*size, slow) {
			failed = true
		}
	}
	if failed {
		log.Fatal("delivery or room membership check failed; see per-client results")
	}
}

func runRound(size int, slow bool) bool {
	prefix := fmt.Sprintf("run%d", time.Now().UnixMilli())
	clients := make([]*websocket.Conn, size)
	tokens := make([]string, size)
	done := make([]chan result, size)
	ready := make(chan struct{}, size)
	slowID := 0
	for i := range clients {
		name := fmt.Sprintf("%s-%d", prefix, i)
		data := map[string]string{"username": name, "nickname": name, "password": "local-study-only"}
		api("POST", "/register", "", data, nil)
		var login struct {
			Token  string
			UserID int
		}
		api("POST", "/login", "", data, &login)
		tokens[i] = login.Token
		c, _, err := websocket.DefaultDialer.Dial("ws://"+host+"/ws", nil)
		check(err)
		clients[i] = c
		defer c.Close()
		check(c.SetReadDeadline(time.Now().Add(10 * time.Second)))
		check(c.WriteMessage(websocket.TextMessage, []byte("auth|"+login.Token)))
		for {
			_, msg, err := c.ReadMessage()
			check(err)
			if strings.TrimSpace(string(msg)) == "[系统] 认证成功" {
				break
			}
		}
		if i == size-1 {
			slowID = login.UserID
		}
		done[i] = make(chan result, 1)
		// Drain setup traffic and process heartbeats even while later accounts register.
		go func(i int, c *websocket.Conn) {
			check(c.SetReadDeadline(time.Now().Add(5 * time.Minute)))
			for {
				_, buf, err := c.ReadMessage()
				check(err)
				var m struct{ Type, Content string }
				if json.Unmarshal(buf, &m) == nil && m.Type == "room" && m.Content == "study-start" {
					break
				}
			}
			ready <- struct{}{}
			if slow && i == size-1 {
				return
			} // Keep socket open, stop reading only after setup.
			check(c.SetReadDeadline(time.Now().Add(60 * time.Second)))
			read(c, done[i])
		}(i, c)
	}
	api("POST", "/api/rooms", tokens[0], map[string]string{"name": prefix}, nil)
	var rooms []struct {
		ID   int
		Name string
	}
	api("GET", "/api/rooms", tokens[0], nil, &rooms)
	id := 0
	for _, room := range rooms {
		if room.Name == prefix {
			id = room.ID
		}
	}
	if id == 0 {
		panic("room not found")
	}
	base := fmt.Sprintf("/api/rooms/%d", id)
	for i := 1; i < size; i++ {
		api("POST", base+"/membership", tokens[i], nil, nil)
	}
	members := func() map[int]bool {
		var rows []struct{ ID int }
		api("GET", base+"/members", tokens[0], nil, &rows)
		ids := make(map[int]bool, len(rows))
		for _, r := range rows {
			ids[r.ID] = true
		}
		return ids
	}
	if len(members()) != size {
		panic("room size mismatch")
	}
	send := func(content string) {
		check(clients[0].SetWriteDeadline(time.Now().Add(5 * time.Second)))
		check(clients[0].WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf("room|%d|%s", id, content))))
	}
	send("study-start")
	timeout := time.After(15 * time.Second)
	for range size {
		select {
		case <-ready:
		case <-timeout:
			panic("start marker timed out")
		}
	}
	pad := strings.Repeat("z", 16*1024)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	start := time.Now()
	for i := range messages {
		<-tick.C
		send(fmt.Sprintf("study/%d/%d/%s", i, time.Now().UnixNano(), pad))
	}
	send("study-end")
	fmt.Printf("slow=%t clients=%d C_user_id=%d messages=%d elapsed=%.3fs\n", slow, size, slowID, messages, time.Since(start).Seconds())
	passed := true
	for i, ch := range done {
		if slow && i == size-1 {
			continue
		}
		r := <-ch
		sort.Float64s(r.lat)
		p99 := math.NaN()
		if len(r.lat) > 0 {
			p99 = r.lat[int(math.Ceil(.99*float64(len(r.lat))))-1]
		}
		fmt.Printf("client=%d received=%d duplicates=%d end=%t p99_ms=%.3f error=%v\n", i, len(r.seq), r.duplicates, r.end, p99, r.err)
		if len(r.seq) != messages || r.duplicates != 0 || !r.end {
			passed = false
		}
	}
	final := members()
	fmt.Printf("remaining=%d C_online=%t\n", len(final), final[slowID])
	if slow {
		return passed && len(final) == size-1 && !final[slowID]
	}
	return passed && len(final) == size
}
