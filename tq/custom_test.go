package tq

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"testing"

	"github.com/git-lfs/git-lfs/v3/lfsapi"
	"github.com/git-lfs/git-lfs/v3/lfshttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomTransferBasicConfig(t *testing.T) {
	path := "/path/to/binary"
	cli, err := lfsapi.NewClient(lfshttp.NewContext(nil, nil, map[string]string{
		"lfs.customtransfer.testsimple.path": path,
	}))
	require.Nil(t, err)

	m := NewManifest(nil, cli, "", "")
	u := m.NewUploadAdapter("testsimple")
	assert.NotNil(t, u, "Upload adapter should be present")
	cu, _ := u.(*customAdapter)
	assert.NotNil(t, cu, "Upload adapter should be customAdapter")
	assert.Equal(t, cu.path, path, "Path should be correct")
	assert.Equal(t, cu.args, "", "args should be blank")
	assert.Equal(t, cu.concurrent, true, "concurrent should be defaulted")

	d := m.NewDownloadAdapter("testsimple")
	assert.NotNil(t, d, "Download adapter should be present")
	cd, _ := u.(*customAdapter)
	assert.NotNil(t, cd, "Download adapter should be customAdapter")
	assert.Equal(t, cd.path, path, "Path should be correct")
	assert.Equal(t, cd.args, "", "args should be blank")
	assert.Equal(t, cd.concurrent, true, "concurrent should be defaulted")
}

func TestCustomTransferDownloadConfig(t *testing.T) {
	path := "/path/to/binary"
	args := "-c 1 --whatever"
	cli, err := lfsapi.NewClient(lfshttp.NewContext(nil, nil, map[string]string{
		"lfs.customtransfer.testdownload.path":       path,
		"lfs.customtransfer.testdownload.args":       args,
		"lfs.customtransfer.testdownload.concurrent": "false",
		"lfs.customtransfer.testdownload.direction":  "download",
	}))
	require.Nil(t, err)

	m := NewManifest(nil, cli, "", "")
	u := m.NewUploadAdapter("testdownload")
	assert.NotNil(t, u, "Upload adapter should always be created")
	cu, _ := u.(*customAdapter)
	assert.Nil(t, cu, "Upload adapter should NOT be custom (default to basic)")

	d := m.NewDownloadAdapter("testdownload")
	assert.NotNil(t, d, "Download adapter should be present")
	cd, _ := d.(*customAdapter)
	assert.NotNil(t, cd, "Download adapter should be customAdapter")
	assert.Equal(t, cd.path, path, "Path should be correct")
	assert.Equal(t, cd.args, args, "args should be correct")
	assert.Equal(t, cd.concurrent, false, "concurrent should be set")
}

func TestCustomTransferUploadConfig(t *testing.T) {
	path := "/path/to/binary"
	args := "-c 1 --whatever"
	cli, err := lfsapi.NewClient(lfshttp.NewContext(nil, nil, map[string]string{
		"lfs.customtransfer.testupload.path":       path,
		"lfs.customtransfer.testupload.args":       args,
		"lfs.customtransfer.testupload.concurrent": "false",
		"lfs.customtransfer.testupload.direction":  "upload",
	}))
	require.Nil(t, err)

	m := NewManifest(nil, cli, "", "")
	d := m.NewDownloadAdapter("testupload")
	assert.NotNil(t, d, "Download adapter should always be created")
	cd, _ := d.(*customAdapter)
	assert.Nil(t, cd, "Download adapter should NOT be custom (default to basic)")

	u := m.NewUploadAdapter("testupload")
	assert.NotNil(t, u, "Upload adapter should be present")
	cu, _ := u.(*customAdapter)
	assert.NotNil(t, cu, "Upload adapter should be customAdapter")
	assert.Equal(t, cu.path, path, "Path should be correct")
	assert.Equal(t, cu.args, args, "args should be correct")
	assert.Equal(t, cu.concurrent, false, "concurrent should be set")
}

func TestCustomTransferBothConfig(t *testing.T) {
	path := "/path/to/binary"
	args := "-c 1 --whatever --yeah"
	cli, err := lfsapi.NewClient(lfshttp.NewContext(nil, nil, map[string]string{
		"lfs.customtransfer.testboth.path":       path,
		"lfs.customtransfer.testboth.args":       args,
		"lfs.customtransfer.testboth.concurrent": "yes",
		"lfs.customtransfer.testboth.direction":  "both",
	}))
	require.Nil(t, err)

	m := NewManifest(nil, cli, "", "")
	d := m.NewDownloadAdapter("testboth")
	assert.NotNil(t, d, "Download adapter should be present")
	cd, _ := d.(*customAdapter)
	assert.NotNil(t, cd, "Download adapter should be customAdapter")
	assert.Equal(t, cd.path, path, "Path should be correct")
	assert.Equal(t, cd.args, args, "args should be correct")
	assert.Equal(t, cd.concurrent, true, "concurrent should be set")

	u := m.NewUploadAdapter("testboth")
	assert.NotNil(t, u, "Upload adapter should be present")
	cu, _ := u.(*customAdapter)
	assert.NotNil(t, cu, "Upload adapter should be customAdapter")
	assert.Equal(t, cu.path, path, "Path should be correct")
	assert.Equal(t, cu.args, args, "args should be correct")
	assert.Equal(t, cu.concurrent, true, "concurrent should be set")
}

func TestCustomTransferServerConfigInjected(t *testing.T) {
	path := "/path/to/binary"
	cli, err := lfsapi.NewClient(lfshttp.NewContext(nil, nil, map[string]string{
		"lfs.customtransfer.desync.path": path,
	}))
	require.Nil(t, err)

	m := NewManifest(nil, cli, "", "").Upgrade()
	// Simulate auto-negotiation setting the config on the manifest.
	m.standaloneTransferConfig = map[string]interface{}{
		"stores":      []interface{}{"s3://bucket/chunks"},
		"index-store": "s3://bucket/index",
	}

	d := m.NewAdapter("desync", Download)
	assert.NotNil(t, d)
	cd, ok := d.(*customAdapter)
	assert.True(t, ok)
	assert.NotNil(t, cd.serverConfig, "serverConfig should be injected")
	assert.Equal(t, "s3://bucket/index", cd.serverConfig["index-store"])
}

func TestCustomTransferServerConfigNilWhenNotSet(t *testing.T) {
	path := "/path/to/binary"
	cli, err := lfsapi.NewClient(lfshttp.NewContext(nil, nil, map[string]string{
		"lfs.customtransfer.myagent.path": path,
	}))
	require.Nil(t, err)

	m := NewManifest(nil, cli, "", "").Upgrade()
	// No standaloneTransferConfig set — adapter should have nil serverConfig.
	d := m.NewAdapter("myagent", Download)
	assert.NotNil(t, d)
	cd, ok := d.(*customAdapter)
	assert.True(t, ok)
	assert.Nil(t, cd.serverConfig)
}

func TestCustomTransferInitRequestWithConfig(t *testing.T) {
	config := map[string]interface{}{
		"stores":     []interface{}{"s3://bucket"},
		"chunk-size": "16:64:256",
	}
	req := NewCustomAdapterInitRequest("download", "origin", true, 8, config)
	data, err := json.Marshal(req)
	assert.Nil(t, err)

	var parsed map[string]interface{}
	json.Unmarshal(data, &parsed)
	assert.Equal(t, "init", parsed["event"])
	assert.NotNil(t, parsed["config"], "config should be present in JSON")
	cfg := parsed["config"].(map[string]interface{})
	assert.Equal(t, "16:64:256", cfg["chunk-size"])
}

func TestCustomTransferInitRequestWithoutConfig(t *testing.T) {
	req := NewCustomAdapterInitRequest("download", "origin", true, 8, nil)
	data, err := json.Marshal(req)
	assert.Nil(t, err)

	var parsed map[string]interface{}
	json.Unmarshal(data, &parsed)
	_, hasConfig := parsed["config"]
	assert.False(t, hasConfig, "config should be absent from JSON when nil (omitempty)")
}

func TestInitRequestSupportsPipelined(t *testing.T) {
	// When concurrent=true, supportspipelined should be true
	req := NewCustomAdapterInitRequest("download", "origin", true, 8, nil)
	data, _ := json.Marshal(req)
	var parsed map[string]interface{}
	json.Unmarshal(data, &parsed)
	assert.Equal(t, true, parsed["supportspipelined"])

	// When concurrent=false, supportspipelined should be false
	req2 := NewCustomAdapterInitRequest("download", "origin", false, 1, nil)
	data2, _ := json.Marshal(req2)
	var parsed2 map[string]interface{}
	json.Unmarshal(data2, &parsed2)
	assert.Equal(t, false, parsed2["supportspipelined"])
}

func TestInitResponsePipelinedField(t *testing.T) {
	// Agent responds with pipelined=true
	jsonData := `{"pipelined": true}`
	var resp customAdapterResponseMessage
	err := json.Unmarshal([]byte(jsonData), &resp)
	assert.Nil(t, err)
	assert.True(t, resp.Pipelined)

	// Agent responds with empty object (old agent)
	jsonData2 := `{}`
	var resp2 customAdapterResponseMessage
	err = json.Unmarshal([]byte(jsonData2), &resp2)
	assert.Nil(t, err)
	assert.False(t, resp2.Pipelined)
}

func TestPipelinedReaderDispatchesByOID(t *testing.T) {
	adapter := &customAdapter{
		adapterBase: newAdapterBase(nil, "test", Download, nil),
	}
	adapter.transferImpl = adapter

	pctx := &pipelinedContext{
		pending:      make(map[string]chan *customAdapterResponseMessage),
		readerDoneCh: make(chan struct{}),
	}
	adapter.pipelined = true
	adapter.pctx = pctx

	// Register two pending OIDs
	ch1 := adapter.registerPending("oid-aaa")
	ch2 := adapter.registerPending("oid-bbb")

	// Simulate reader dispatching responses
	pctx.pendingMu.Lock()
	pctx.pending["oid-aaa"] <- &customAdapterResponseMessage{
		Event: "progress", Oid: "oid-aaa", BytesSoFar: 100,
	}
	pctx.pending["oid-bbb"] <- &customAdapterResponseMessage{
		Event: "complete", Oid: "oid-bbb",
	}
	pctx.pending["oid-aaa"] <- &customAdapterResponseMessage{
		Event: "complete", Oid: "oid-aaa",
	}
	pctx.pendingMu.Unlock()

	// Verify ch1 receives its messages in order
	msg1 := <-ch1
	assert.Equal(t, "progress", msg1.Event)
	assert.Equal(t, "oid-aaa", msg1.Oid)
	assert.Equal(t, int64(100), msg1.BytesSoFar)

	msg2 := <-ch1
	assert.Equal(t, "complete", msg2.Event)
	assert.Equal(t, "oid-aaa", msg2.Oid)

	// Verify ch2 receives its message
	msg3 := <-ch2
	assert.Equal(t, "complete", msg3.Event)
	assert.Equal(t, "oid-bbb", msg3.Oid)

	adapter.unregisterPending("oid-aaa")
	adapter.unregisterPending("oid-bbb")
}

func TestPipelinedReaderErrorClosesChannels(t *testing.T) {
	pctx := &pipelinedContext{
		pending:      make(map[string]chan *customAdapterResponseMessage),
		readerDoneCh: make(chan struct{}),
	}

	ch := make(chan *customAdapterResponseMessage, 10)
	pctx.pending["oid-aaa"] = ch

	// Simulate reader goroutine exiting with an error:
	// set readerErr and close all channels.
	pctx.readerErr = fmt.Errorf("broken pipe")
	close(ch)
	delete(pctx.pending, "oid-aaa")
	close(pctx.readerDoneCh)

	// A DoTransfer goroutine reading from the channel should see it closed.
	_, ok := <-ch
	assert.False(t, ok, "channel should be closed")

	// readerDoneCh should be readable
	select {
	case <-pctx.readerDoneCh:
		// expected
	default:
		t.Fatal("readerDoneCh should be closed")
	}

	assert.Contains(t, pctx.readerErr.Error(), "broken pipe")
}

func TestPipelinedSendMessageSerialized(t *testing.T) {
	// Verify that sendMessagePipelined writes valid JSON with a newline.
	pr, pw := io.Pipe()
	adapter := &customAdapter{
		adapterBase: newAdapterBase(nil, "test", Download, nil),
	}
	adapter.transferImpl = adapter
	adapter.pipelined = true
	adapter.pctx = &pipelinedContext{
		stdin:        pw,
		pending:      make(map[string]chan *customAdapterResponseMessage),
		readerDoneCh: make(chan struct{}),
	}

	go func() {
		adapter.sendMessagePipelined(NewCustomAdapterDownloadRequest("oid-abc", 1024, nil))
		pw.Close()
	}()

	scanner := bufio.NewScanner(pr)
	assert.True(t, scanner.Scan(), "should read one line")
	line := scanner.Text()

	var parsed map[string]interface{}
	err := json.Unmarshal([]byte(line), &parsed)
	assert.Nil(t, err)
	assert.Equal(t, "download", parsed["event"])
	assert.Equal(t, "oid-abc", parsed["oid"])
}
