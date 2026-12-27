package asc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"shipipa/internal/desktop"
	"sort"
	"time"
)

type Event struct {
	Phase     string `json:"phase"`
	Message   string `json:"message"`
	UploadID  string `json:"uploadId,omitempty"`
	Bytes     int64  `json:"bytes"`
	Confirmed int64  `json:"confirmed"`
	Next      string `json:"next,omitempty"`
}
type Notify func(Event)
type operation struct {
	Method, URL                string
	Offset, Length, PartNumber int64
	Expiration                 string
	RequestHeaders             []struct{ Name, Value string }
}
type fileItem struct {
	ID, Type   string
	Attributes struct {
		FileName, AssetType, UTI string
		FileSize                 int64
		UploadOperations         []operation
		AssetDeliveryState       state
	}
}
type fileResponse struct{ Data fileItem }
type uploadItem struct {
	ID, Type   string
	Attributes struct {
		State                                                 state
		CFBundleShortVersionString, CFBundleVersion, Platform string
	}
}
type uploadResponse struct {
	Data     uploadItem
	Included []struct {
		Type       string
		Attributes struct{ ProcessingState string }
	}
}

func resource(kind string, attrs obj, rel, other, id string) obj {
	return obj{"data": obj{"type": kind, "attributes": attrs, "relationships": obj{rel: obj{"data": obj{"type": other, "id": id}}}}}
}
func validOps(ops []operation, size int64) error {
	sort.Slice(ops, func(i, j int) bool { return ops[i].Offset < ops[j].Offset })
	var offset int64
	for _, o := range ops {
		if o.Method != "PUT" || o.Offset != offset || o.Length <= 0 || o.Length > size-offset {
			return errors.New("苹果返回的上传分片无效或有重叠。")
		}
		if err := checkOperation(o); err != nil {
			return err
		}
		offset += o.Length
	}
	if size < 1 || offset != size {
		return errors.New("苹果返回的分片未覆盖整个 IPA。")
	}
	return nil
}

type meter struct {
	io.Reader
	pos  int64
	next time.Time
	tell func(int64)
}

func (m *meter) Read(b []byte) (int, error) {
	n, e := m.Reader.Read(b)
	m.pos += int64(n)
	if time.Now().After(m.next) {
		m.tell(m.pos)
		m.next = time.Now().Add(160 * time.Millisecond)
	}
	return n, e
}

// Intent is constrained at the desktop boundary as well. Check never writes to
// Apple. Resume may only use a verified, pre-existing reservation.
type Options struct{ Directory, Intent, ExpectedUpload string }
type flow struct {
	*Client
	wrote                                     bool
	ctx                                       context.Context
	a                                         App
	version, build, checksum, sha, name, mode string
	expectedUpload, createError               string
	f                                         *os.File
	orig                                      os.FileInfo
	emit                                      Notify
	j                                         journal
}

func (d *flow) event(phase, text, next string, n int64) {
	ack := d.j.record.Ack
	if d.sha == "" || d.j.record.Digest != d.sha {
		ack = 0
	}
	if n < 0 {
		n = ack
	}
	if phase == "done" || phase == "processing" {
		n = d.orig.Size()
		ack = n
	}
	d.emit(Event{Phase: phase, Message: text, UploadID: d.j.record.Upload, Next: next, Bytes: n, Confirmed: ack})
}
func (d *flow) hold(text, action string) error {
	d.event("pending", text, action, -1)
	return nil
}
func (d *flow) unchanged() bool {
	st, e := d.f.Stat()
	return e == nil && st.Size() == d.orig.Size() && st.ModTime().Equal(d.orig.ModTime())
}
func (c *Client) Deliver(ctx context.Context, f *os.File, a App, version, build string, notify Notify, opt Options) error {
	if !appID.MatchString(a.ID) || version == "" || build == "" {
		return errors.New("缺少应用或构建标识。")
	}
	switch opt.Intent {
	case "start", "check", "resume":
	case "adopt":
		if !idFormat.MatchString(opt.ExpectedUpload) {
			return errors.New("缺少待接续的已核对任务 ID。")
		}
	default:
		return errors.New("请选择可用的操作。")
	}
	orig, e := f.Stat()
	if e != nil || orig.Size() <= 0 {
		return errors.New("无法读取 IPA 大小。")
	}
	j := journal{dir: opt.Directory, key: runKey(a, version, build)}
	unlock, e := desktop.Lock(j.key)
	if e != nil {
		return errors.New("此版本正在另一个窗口处理，或无法获得本机任务锁。请先核对其他窗口。")
	}
	defer unlock()
	if e = j.load(); e != nil {
		return e
	}

	d := &flow{Client: c, ctx: ctx, f: f, orig: orig, a: a, version: version, build: build, mode: opt.Intent, expectedUpload: opt.ExpectedUpload, name: filepath.Base(f.Name()), emit: notify, j: j}
	d.event("hash", "正在核对本地文件指纹", "", 0)
	d.checksum, d.sha, e = hashes(ctx, f, orig.Size(), notify)
	if e != nil {
		return e
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !d.unchanged() {
		return errors.New("校验期间 IPA 已变化，请重新选择。")
	}
	if j.record.Digest == d.sha && (j.record.Ack > orig.Size() || ((j.record.Phase == "commit" || j.record.Phase == "submitted" || j.record.Phase == "done") && j.record.Ack != orig.Size())) {
		return badRecord
	}
	d.event("reconcile", "核对苹果端同一版本与构建号", "", -1)
	return d.reconcile()
}

type pageLinks struct{ Next string }

func (d *flow) findUpload() (*uploadItem, bool, error) {
	q := url.Values{"filter[cfBundleShortVersionString]": {d.version}, "filter[cfBundleVersion]": {d.build}, "filter[platform]": {"IOS"}, "limit": {"200"}}
	var page struct {
		Data  []uploadItem
		Links pageLinks
		Meta  struct{ Paging struct{ Total int } }
	}
	if e := d.api(d.ctx, "GET", "apps/"+d.a.ID+"/buildUploads?"+q.Encode(), nil, &page); e != nil {
		return nil, false, e
	}
	if page.Data == nil || page.Links.Next != "" || page.Meta.Paging.Total > len(page.Data) {
		return nil, false, errors.New("上传记录列表不完整，请在 App Store Connect 核实。")
	}
	var active *uploadItem
	priorFailed := false
	for n, v := range page.Data {
		a := v.Attributes
		if v.Type != "buildUploads" || !idFormat.MatchString(v.ID) || a.CFBundleShortVersionString != d.version || a.CFBundleVersion != d.build || a.Platform != "IOS" {
			return nil, false, errors.New("苹果返回的应用或版本信息不一致。")
		}
		if a.State.State == "FAILED" {
			priorFailed = priorFailed || d.j.record.Upload == v.ID
			continue
		}
		if active != nil {
			return nil, false, errors.New("发现多个同版本任务，请在 App Store Connect 手动核对。")
		}
		active = &page.Data[n]
	}
	return active, priorFailed, nil
}
func (d *flow) reconcile() error {
	v, failed, e := d.findUpload()
	if d.ctx.Err() != nil {
		return d.ctx.Err()
	}
	r := &d.j.record
	if d.mode == "adopt" {
		if e != nil || v == nil || v.ID != d.expectedUpload {
			return d.hold("原空任务记录已变更，已停止。请重新核对。", "check")
		}
		if r.Phase != "" && !(r.Phase == "creating" && r.Digest == d.sha && r.NameHash == fingerprint(d.name) && r.Upload == "") {
			return d.hold("本机已有其他接续记录，不能接管。", "check")
		}
		return d.inspectEmpty(v.ID, true)
	}
	if e != nil {
		if r.Upload != "" {
			return d.observeOnly("记录列表暂时不可用。")
		}
		if r.Phase != "" && r.Phase != "rejected" {
			return d.hold("未能核实上一次请求。"+e.Error(), "check")
		}
		return fmt.Errorf("核对失败，尚未开始上传。%w", e)
	}
	if v == nil {
		if failed {
			if d.mode != "start" || r.Digest == d.sha {
				d.event("failed", "苹果已将原任务标为失败，请检查后台详情并选择修复后的发布包。", "other", -1)
				return nil
			}
			*r = receipt{}
		}
		if r.Upload != "" {
			return d.observeOnly("列表中暂未找到原任务。")
		}
		if r.Phase == "creating" {
			return d.hold("上次创建的响应不明确，尚未查到唯一记录。请稍后重新核对，或使用新构建号。", "check")
		}
		if d.mode != "start" {
			return d.hold("未发现可接续的任务。本次只做核对，未创建上传。", "start")
		}
		return d.reserve()
	}
	if v.ID != r.Upload || r.Digest != d.sha {
		// Another tool (or an ambiguous create) may own the upload. A version
		// match alone is never permission to send bytes to that reservation.
		if d.mode == "check" && (r.Phase == "" || (r.Phase == "creating" && r.Digest == d.sha && r.NameHash == fingerprint(d.name) && r.Upload == "")) {
			return d.inspectEmpty(v.ID, false)
		}
		d.j.record = receipt{Upload: v.ID}
		reason := "同构建号已有任务，无法证明它与当前文件一致。"
		if d.createError != "" {
			reason += " 创建响应：" + d.createError
		}
		return d.observeOnly(reason)
	}
	u, e := d.status()
	if e != nil {
		return d.hold("无法读取原任务。"+e.Error(), "check")
	}
	if u.Data.Attributes.State.State != "AWAITING_UPLOAD" {
		return d.monitor(&u)
	}
	if r.Phase == "submitted" || r.Phase == "done" || r.Phase == "failed" {
		return d.hold("原任务已提交或终止，但当前状态尚未同步。请核对苹果端详情。", "check")
	}
	return d.recoverFile()
}
func (d *flow) observeOnly(reason string) error {
	u, e := d.status()
	if e != nil {
		return d.hold(reason+" "+e.Error(), "check")
	}
	if u.Data.Attributes.State.State == "AWAITING_UPLOAD" {
		return d.hold(reason+" 苹果状态：等待上传。为避免重复提交，本次只查询状态；可重新核对文件登记情况。", "check")
	}
	return d.monitor(&u)
}

// A reservation with no registered files may be adopted only after a
// user requests the exact previously inspected ID; no DELETE, no second POST
// buildUploads, and no reuse of a file resource based on name/size.
func (d *flow) inspectEmpty(id string, confirmed bool) error {
	original := d.j.record
	d.j.record = receipt{Upload: id}
	u, e := d.status()
	if e != nil {
		return d.hold("无法核对原任务。"+e.Error(), "check")
	}
	if u.Data.Attributes.State.State != "AWAITING_UPLOAD" {
		return d.external(u)
	}
	if len(u.Included) != 0 {
		return d.hold("苹果端已有构建详情，不能接管。", "check")
	}
	var page struct {
		Data  []fileItem
		Links pageLinks
		Meta  struct{ Paging struct{ Total int } }
	}
	if e := d.api(d.ctx, "GET", "buildUploads/"+id+"/buildUploadFiles?limit=200", nil, &page); e != nil {
		return d.hold("苹果状态：等待上传；无法核对文件登记。"+e.Error(), "check")
	}
	if page.Data == nil || page.Links.Next != "" || page.Meta.Paging.Total > len(page.Data) {
		return d.hold("苹果文件记录不完整，不能接管。", "check")
	}
	if len(page.Data) != 0 {
		return d.hold(fmt.Sprintf("苹果状态：等待上传；已有 %d 个文件登记，无法安全确认归属。本次没有传输文件。", len(page.Data)), "check")
	}
	if !confirmed {
		return d.hold("苹果状态：等待上传；已确认原任务没有登记任何文件。确认没有其他上传器处理此任务后，可继续这个空任务，不会创建第二个构建任务。", "adopt")
	}
	if err := d.ctx.Err(); err != nil {
		return err
	}
	if !d.unchanged() {
		return d.hold("本地 IPA 在核对期间发生变化，已停止。", "check")
	}
	d.j.record = receipt{Upload: id, Digest: d.sha, NameHash: fingerprint(d.name)}
	if e := d.j.save("reserved"); e != nil {
		d.j.record = original
		return e
	}
	return d.register()
}

// Status reads for another submitter must never publish local success, change
// receipts, or report bytes for an unverified IPA.
func (d *flow) external(v uploadResponse) error {
	st := v.Data.Attributes.State.State
	for _, b := range v.Included {
		if b.Type == "builds" && (b.Attributes.ProcessingState == "INVALID" || b.Attributes.ProcessingState == "FAILED") {
			st = "FAILED"
		}
	}
	msg := "同版本存在其他上传记录，未确认与所选文件一致。本次未发送文件。"
	switch st {
	case "COMPLETE":
		msg += "该记录的上传处理已完成，请到后台核对。"
	case "PROCESSING":
		msg += "该记录正在处理。"
	case "FAILED":
		msg += "该记录处理失败。"
	default:
		msg += "请在 App Store Connect 查看。"
	}
	d.emit(Event{Phase: "existing", Message: msg, Next: "check", UploadID: v.Data.ID})
	return nil
}
func (d *flow) reserve() error {
	if !d.unchanged() {
		return errors.New("文件已变化，已停止创建任务。")
	}
	d.j.record = receipt{Digest: d.sha, NameHash: fingerprint(d.name)}
	if e := d.j.save("creating"); e != nil {
		return e
	}
	d.event("reserve", "正在创建上传任务", "", 0)
	if d.ctx.Err() != nil {
		_ = d.j.save("rejected")
		return d.ctx.Err()
	}
	var u uploadResponse
	e := d.api(d.ctx, "POST", "buildUploads", resource("buildUploads", obj{"cfBundleShortVersionString": d.version, "cfBundleVersion": d.build, "platform": "IOS"}, "app", "apps", d.a.ID), &u)
	if e != nil || !idFormat.MatchString(u.Data.ID) {
		if e != nil && !ambiguous(e) {
			if err := d.j.save("rejected"); err != nil {
				return err
			}
			return fmt.Errorf("创建上传任务失败。%w", e)
		}
		if d.ctx.Err() != nil {
			return d.ctx.Err()
		}
		if e != nil {
			d.createError = e.Error()
		} else {
			d.createError = "未返回有效任务 ID。"
		}
		d.event("reconcile", "创建结果未知，正在核对同版本记录", "", 0)
		return d.reconcile()
	}
	if !d.validUpload(u.Data) {
		return d.hold("创建响应的版本或平台不一致，请先核对原任务。", "check")
	}
	d.j.record.Upload = u.Data.ID
	if e := d.j.save("reserved"); e != nil {
		return e
	}
	switch u.Data.Attributes.State.State {
	case "AWAITING_UPLOAD":
		return d.register()
	case "PROCESSING", "COMPLETE", "FAILED":
		return d.monitor(&u)
	default:
		return d.observeOnly("未能确认新建任务状态。")
	}
}
func (d *flow) register() error {
	r := &d.j.record
	if d.ctx.Err() != nil {
		return d.ctx.Err()
	}
	if e := d.j.save("registering"); e != nil {
		return e
	}
	d.event("reserve", "正在登记 IPA 并获取分片地址", "", 0)
	var file fileResponse
	e := d.api(d.ctx, "POST", "buildUploadFiles", resource("buildUploadFiles", obj{"assetType": "ASSET", "uti": "com.apple.ipa", "fileName": d.name, "fileSize": d.orig.Size()}, "buildUpload", "buildUploads", r.Upload), &file)
	if e != nil || !idFormat.MatchString(file.Data.ID) {
		if e != nil && !ambiguous(e) {
			if err := d.j.save("reserved"); err != nil {
				return err
			}
			return fmt.Errorf("登记 IPA 失败。%w", e)
		}
		if d.ctx.Err() != nil {
			return d.ctx.Err()
		}
		d.mode = "check"
		return d.recoverFile()
	}
	a := file.Data.Attributes
	if (a.FileName != "" && a.FileName != d.name) || (a.FileSize != 0 && a.FileSize != d.orig.Size()) || (a.UTI != "" && a.UTI != "com.apple.ipa") || (a.AssetType != "" && a.AssetType != "ASSET") {
		return d.hold("登记响应与所选文件不一致，已停止传输。", "check")
	}
	r.File = file.Data.ID
	if e := d.j.save("transfer"); e != nil {
		return e
	}
	return d.transfer(file.Data, false)
}
func (d *flow) recoverFile() error {
	r := &d.j.record
	if r.NameHash != fingerprint(d.name) {
		return d.hold("文件名已变更，请用原文件名重新选择 IPA。", "check")
	}
	var page struct {
		Data  []fileItem
		Links pageLinks
		Meta  struct{ Paging struct{ Total int } }
	}
	if e := d.api(d.ctx, "GET", "buildUploads/"+r.Upload+"/buildUploadFiles?limit=200", nil, &page); e != nil {
		return d.hold("无法确认文件登记结果。"+e.Error(), "check")
	}
	if page.Data == nil || page.Links.Next != "" || page.Meta.Paging.Total > len(page.Data) {
		return d.hold("文件记录不完整。请在苹果后台核对。", "check")
	}
	if len(page.Data) == 0 && r.Phase == "reserved" && r.File == "" {
		if d.mode == "resume" {
			return d.register()
		}
		return d.hold("已找到空的上传任务，确认后可在原任务登记 IPA。", "resume")
	}
	var found string
	for _, v := range page.Data {
		if v.Attributes.AssetType != "ASSET" {
			continue
		}
		if found != "" || !idFormat.MatchString(v.ID) || v.Type != "buildUploadFiles" || !d.matchFile(v) {
			return d.hold("同任务中存在其他文件或记录不一致，已暂停。", "check")
		}
		found = v.ID
	}
	if found == "" || r.File != "" && found != r.File {
		return d.hold("暂未查到与本机记录一致的文件。为避免重复登记，请稍后核对。", "check")
	}
	if r.File == "" {
		// Neither a filename nor the byte count proves resource ownership.
		return d.hold("苹果已有文件记录，但原登记响应丢失，无法确认文件 ID。请在后台核对或使用新的构建号。", "check")
	}
	var file fileResponse
	if e := d.api(d.ctx, "GET", "buildUploadFiles/"+r.File, nil, &file); e != nil {
		return d.hold("无法确认苹果端的文件状态。"+e.Error(), "check")
	}
	if file.Data.Type != "buildUploadFiles" || file.Data.ID != r.File || !d.matchFile(file.Data) {
		return d.hold("苹果端文件信息不匹配。请检查旧任务。", "check")
	}
	return d.transfer(file.Data, true)
}
func (d *flow) matchFile(v fileItem) bool {
	a := v.Attributes
	return a.FileName == d.name && a.FileSize == d.orig.Size() && a.AssetType == "ASSET" && a.UTI == "com.apple.ipa"
}
func (d *flow) transfer(file fileItem, recovered bool) error {
	r := &d.j.record
	v := file.Attributes.AssetDeliveryState
	switch v.State {
	case "FAILED":
		return errors.New("苹果拒绝了文件，请检查发布包。" + explain(v.Errors))
	case "COMPLETE", "UPLOAD_COMPLETE":
		if r.Ack != d.orig.Size() {
			return d.hold("苹果端已接收文件，但本机确认记录不完整。请到后台核对。", "check")
		}
		return d.monitor(nil)
	case "AWAITING_UPLOAD":
	case "":
		if recovered {
			return d.hold("无法确定文件的上传状态。", "check")
		}
	default:
		return d.hold("未知的文件状态，请到 App Store Connect 核实。", "check")
	}
	if recovered && r.Phase == "commit" {
		return d.hold("确认请求已发出，苹果仍显示等待。请稍后重新核对，避免重复确认。", "check")
	}
	ops := file.Attributes.UploadOperations
	size := d.orig.Size()
	if e := validOps(ops, size); e != nil {
		return e
	}
	plan := planHash(ops)
	if r.Plan != "" && plan != r.Plan {
		return d.hold("苹果返回了不同的分片计划，无法安全续传。请在后台核实。", "check")
	}
	boundary := r.Ack == 0
	for _, o := range ops {
		if o.Offset+o.Length == r.Ack {
			boundary = true
		}
	}
	if !boundary {
		return badRecord
	}
	if recovered && d.mode != "resume" {
		return d.hold(fmt.Sprintf("检测到未完成任务。已确认 %d / %d 字节，可继续原任务。", r.Ack, size), "resume")
	}
	r.Plan = plan
	if e := d.j.save("transfer"); e != nil {
		return e
	}
	for i, o := range ops {
		if o.Offset < r.Ack {
			continue
		}
		for attempt := 0; ; attempt++ {
			if d.ctx.Err() != nil {
				return d.ctx.Err()
			}
			if !d.unchanged() {
				return errors.New("上传时 IPA 已变化，已停止传输。")
			}
			msg := fmt.Sprintf("正在上传第 %d / %d 个分片", i+1, len(ops))
			if attempt > 0 {
				msg += fmt.Sprintf("，第 %d 次重试", attempt)
				d.event("send", msg, "", o.Offset)
				if e := sleep(d.ctx, d.backoff<<(attempt-1)); e != nil {
					return e
				}
			}
			d.wrote = true
			retry, e := d.put(d.ctx, d.f, o, func(n int64) { d.event("send", msg, "", o.Offset+n) })
			if d.ctx.Err() != nil {
				return d.ctx.Err()
			}
			if e == nil {
				r.Ack = o.Offset + o.Length
				if e := d.j.save("transfer"); e != nil {
					return e
				}
				d.event("send", msg, "", r.Ack)
				break
			}
			if !retry || attempt >= 3 {
				return fmt.Errorf("第 %d 个分片未获确认。%w", i+1, e)
			}
		}
	}
	if !d.unchanged() {
		return errors.New("上传期间 IPA 被修改，已停止提交。请重新选取文件。")
	}
	if d.ctx.Err() != nil {
		return d.ctx.Err()
	}
	if e := d.j.save("commit"); e != nil {
		return e
	}
	d.event("commit", "传输结束，正在确认校验值", "", size)
	patch := obj{"data": obj{"type": "buildUploadFiles", "id": r.File, "attributes": obj{"uploaded": true, "sourceFileChecksums": obj{"file": obj{"algorithm": "MD5", "hash": d.checksum}}}}}
	var final fileResponse
	e := d.api(d.ctx, "PATCH", "buildUploadFiles/"+r.File, patch, &final)
	if e != nil && !ambiguous(e) {
		if err := d.j.save("transfer"); err != nil {
			return err
		}
		return fmt.Errorf("苹果未接受确认请求。请先核对原任务再继续。%w", e)
	}
	if d.ctx.Err() != nil {
		return d.ctx.Err()
	}
	if e != nil || final.Data.ID != r.File {
		d.event("reconcile", "确认结果未知，正在查询苹果端状态", "", size)
		u, e2 := d.status()
		if e2 == nil && u.Data.Attributes.State.State != "AWAITING_UPLOAD" {
			return d.monitor(&u)
		}
		return d.hold("确认请求的结果暂时未知，请重新查询。不会自动重复提交。", "check")
	}
	st := final.Data.Attributes.AssetDeliveryState
	if st.State == "FAILED" {
		return errors.New("苹果文件校验失败。" + explain(st.Errors))
	}
	if e := d.j.save("submitted"); e != nil {
		return e
	}
	return d.monitor(nil)
}

func (d *flow) status() (uploadResponse, error) {
	var v uploadResponse
	e := d.api(d.ctx, "GET", "buildUploads/"+d.j.record.Upload+"?include=build", nil, &v)
	if e != nil {
		return v, e
	}
	if v.Data.ID != d.j.record.Upload || !d.validUpload(v.Data) {
		return v, errors.New("任务标识或版本信息不一致。")
	}
	return v, nil
}
func (d *flow) validUpload(v uploadItem) bool {
	a := v.Attributes
	return (v.Type == "" || v.Type == "buildUploads") && (a.Platform == "" || a.Platform == "IOS") && (a.CFBundleVersion == "" || a.CFBundleVersion == d.build) && (a.CFBundleShortVersionString == "" || a.CFBundleShortVersionString == d.version)
}
func (d *flow) monitor(first *uploadResponse) error {
	if first != nil && (d.j.record.File == "" || d.j.record.Digest != d.sha || d.j.record.Ack != d.orig.Size()) {
		return d.external(*first)
	}
	ctx, cancel := context.WithTimeout(d.ctx, 20*time.Minute)
	defer cancel()
	parent := d.ctx
	d.ctx = ctx
	defer func() { d.ctx = parent }()
	d.event("processing", "文件已传输，正在核对苹果处理结果。", "", d.orig.Size())
	for {
		if parent.Err() != nil {
			return parent.Err()
		}
		var v uploadResponse
		var e error
		if first != nil {
			v = *first
			first = nil
		} else {
			v, e = d.status()
		}
		if parent.Err() != nil {
			return parent.Err()
		}
		if ctx.Err() != nil {
			return d.hold("已停止等待。可随时重新查询苹果处理结果。", "check")
		}
		if e != nil {
			return d.hold("文件已提交，暂时无法确认苹果处理结果。"+e.Error(), "check")
		}
		st := v.Data.Attributes.State
		proc := ""
		builds := 0
		for _, b := range v.Included {
			if b.Type == "builds" {
				proc = b.Attributes.ProcessingState
				builds++
			}
		}
		if builds > 1 {
			return d.hold("返回了多个构建，请在苹果后台核对。", "check")
		}
		if st.State == "FAILED" || proc == "INVALID" || proc == "FAILED" {
			if d.j.record.File != "" {
				_ = d.j.save("failed")
			}
			d.event("failed", "苹果处理失败。请在 App Store Connect 查看详情，并选择修复后的包。"+explain(st.Errors), "other", -1)
			return nil
		}
		msg := "苹果正在处理构建版本。可停止等待，稍后再查询。"
		switch st.State {
		case "COMPLETE":
			if builds > 0 && proc != "VALID" && proc != "PROCESSING" {
				return d.hold("上传已完成，构建状态待确认。", "check")
			}
			if proc != "PROCESSING" {
				txt := "苹果已完成上传处理，未返回构建可用状态。请在 TestFlight 查看。"
				if proc == "VALID" {
					txt = "苹果已完成上传处理，构建状态为 VALID。"
				}
				if d.j.record.File != "" {
					_ = d.j.save("done")
				}
				if !d.wrote {
					txt = "已核对原任务，本次没有发送文件。" + txt
				}
				if w := explain(st.Warnings); w != "" {
					txt += " 苹果提示：" + w
				}
				d.event("done", txt, "other", d.orig.Size())
				return nil
			}
		case "PROCESSING":
		case "AWAITING_UPLOAD":
			msg = "苹果尚在确认接收状态，暂勿再次上传。"
		default:
			return d.hold("苹果返回了未知状态，请稍后核对。", "check")
		}
		d.event("processing", msg, "", d.orig.Size())
		if e := sleep(ctx, d.poll); e != nil {
			if parent.Err() != nil {
				return parent.Err()
			}
			return d.hold("已停止等待。可随时重新查询苹果处理结果。", "check")
		}
	}
}
