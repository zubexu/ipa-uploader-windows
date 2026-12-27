package ipa

import (
	"bytes"
	"encoding/asn1"
	"strings"
	"time"
)

type profileData struct {
	TeamIdentifier              []string
	ApplicationIdentifierPrefix []string
	ExpirationDate              time.Time
	ProvisionedDevices          []string
	ProvisionsAllDevices        bool
	Entitlements                struct {
		ID    string `plist:"application-identifier"`
		Team  string `plist:"com.apple.developer.team-identifier"`
		Debug bool   `plist:"get-task-allow"`
		Beta  bool   `plist:"beta-reports-active"`
	}
}

// Extract SignedData.encapContentInfo.eContent. Skip certificates and signer
// infos; parsing the envelope is not verification of the embedded signature.
func cmsContent(b []byte) []byte {
	var envelope struct {
		Type asn1.ObjectIdentifier
		Data struct {
			Version int
			Digests asn1.RawValue
			Content struct {
				Type asn1.ObjectIdentifier
				Data []byte `asn1:"explicit,tag:0"`
			}
		} `asn1:"explicit,tag:0"`
	}
	rest, err := asn1.Unmarshal(b, &envelope)
	if err != nil || len(rest) != 0 || envelope.Type.String() != "1.2.840.113549.1.7.2" || envelope.Data.Content.Type.String() != "1.2.840.113549.1.7.1" {
		return nil
	}
	return envelope.Data.Content.Data
}

func (i *Info) checkProfile(b []byte, now time.Time) {
	data := cmsContent(b)
	if data == nil && bytes.HasPrefix(b, []byte{0x30, 0x80, 0x06, 0x09, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x07, 0x02}) {
		// Some older CMS encoders use indefinite BER lengths.
		data = b
		if start := bytes.Index(b, []byte("<plist")); start >= 0 {
			if end := bytes.Index(b[start:], []byte("</plist>")); end >= 0 {
				data = b[start : start+end+len("</plist>")]
			}
		}
		i.warn("无法识别描述文件的 CMS 封装，请确认 IPA 来自可信的发布流程。")
	}
	var p profileData
	if !decode(data, &p) {
		i.problem("嵌入的描述文件封装或内容已损坏，请重新导出 App Store 发布包。")
		return
	}
	e := p.Entitlements
	switch {
	case p.ProvisionsAllDevices:
		i.Profile = "Enterprise"
		i.problem("企业分发包不能上传至 App Store Connect，请重新导出 App Store 发布包。")
	case e.Debug:
		i.Profile = "Development"
		i.problem("当前是开发签名包，不能上传至 App Store Connect。请重新导出 App Store 发布包。")
	case p.ProvisionedDevices != nil:
		i.Profile = "Ad Hoc"
		i.problem("当前是指定设备的 Ad Hoc 分发包，请重新导出 App Store 发布包。")
	case e.Beta:
		i.Profile = "App Store"
	default:
		i.warn("描述文件未明确标识 App Store 分发类型，请确认导出方式。")
	}
	if len(p.TeamIdentifier) > 0 {
		i.Team = p.TeamIdentifier[0]
	}
	if i.Team == "" {
		i.Team = e.Team
	}
	if !safeText(i.Team, 128) || len(e.ID) > 512 {
		i.Team = ""
		i.problem("描述文件中的开发者团队或应用标识无效。")
		return
	}
	if i.Team == "" {
		i.warn("描述文件中未找到开发者团队 ID。")
	}
	if e.Team != "" && e.Team != i.Team {
		i.problem("描述文件中的团队 ID 与权限声明不一致。")
	}
	if !p.ExpirationDate.IsZero() {
		i.Expires = p.ExpirationDate.UTC().Format(time.RFC3339)
		if !p.ExpirationDate.After(now) {
			i.problem("嵌入的描述文件已过期，请使用有效描述文件重新导出。")
		}
	} else {
		i.problem("描述文件缺少有效期，请重新导出发布包。")
	}
	// Legacy App ID prefixes may differ from team IDs.
	prefix, pattern, ok := strings.Cut(e.ID, ".")
	if !ok || prefix == "" || pattern == "" {
		i.problem("描述文件缺少有效的应用标识。")
		return
	}
	if len(p.ApplicationIdentifierPrefix) > 0 {
		found := false
		for _, s := range p.ApplicationIdentifierPrefix {
			if s == prefix {
				found = true
				break
			}
		}
		if !found {
			i.problem("描述文件中的应用标识前缀不一致。")
		}
	}
	if i.BundleID != "" && pattern != i.BundleID && !(strings.HasSuffix(pattern, "*") && strings.HasPrefix(i.BundleID, strings.TrimSuffix(pattern, "*"))) {
		i.problem("应用包名与描述文件中允许的应用标识不匹配。")
	}
}
