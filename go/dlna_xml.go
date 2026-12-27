// SPDX-License-Identifier: GPL-3.0-only
//
// dlna_xml.go: DLNA 设备描述 / SCPD、SOAP 动作处理、DIDL 元数据解析与 GENA 事件。
package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	dlnaDeviceType = "urn:schemas-upnp-org:device:MediaRenderer:1"
	dlnaAVT        = "urn:schemas-upnp-org:service:AVTransport:1"
	dlnaRCS        = "urn:schemas-upnp-org:service:RenderingControl:1"
	dlnaCMS        = "urn:schemas-upnp-org:service:ConnectionManager:1"
)

// SinkProtocolInfo 向手机声明的可接收媒体类型。手机 App 会先查这里判断
// “这台设备能不能播我这个视频/音乐/照片”，没有对应 MIME 可能直接把设备从列表过滤掉。
const dlnaSinkProtocolInfo = "http-get:*:video/mp4:*,http-get:*:video/x-m4v:*,http-get:*:video/webm:*,http-get:*:video/quicktime:*,http-get:*:video/3gpp:*,http-get:*:video/x-matroska:*,http-get:*:audio/mpeg:*,http-get:*:audio/mp4:*,http-get:*:audio/x-m4a:*,http-get:*:audio/aac:*,http-get:*:audio/flac:*,http-get:*:audio/wav:*,http-get:*:audio/x-wav:*,http-get:*:audio/ogg:*,http-get:*:image/jpeg:*,http-get:*:image/png:*,http-get:*:image/gif:*,http-get:*:image/webp:*,http-get:*:image/bmp:*"

func xmlEsc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (d *dlnaService) deviceDescription() []byte {
	d.mu.Lock()
	uuid := d.uuid
	d.mu.Unlock()
	friendly := xmlEsc(d.friendlyName())
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString(`<root xmlns="urn:schemas-upnp-org:device-1-0" xmlns:dlna="urn:schemas-dlna-org:device-1-0">`)
	b.WriteString(`<specVersion><major>1</major><minor>0</minor></specVersion>`)
	b.WriteString(`<device>`)
	b.WriteString(`<deviceType>` + dlnaDeviceType + `</deviceType>`)
	b.WriteString(`<friendlyName>` + friendly + `</friendlyName>`)
	b.WriteString(`<manufacturer>` + xmlEsc(dlnaManufacturer) + `</manufacturer>`)
	b.WriteString(`<modelDescription>光埠快传 DLNA 媒体投屏接收端</modelDescription>`)
	b.WriteString(`<modelName>` + xmlEsc(dlnaModelName) + `</modelName>`)
	b.WriteString(`<modelNumber>` + appVersion + `</modelNumber>`)
	b.WriteString(`<UDN>uuid:` + uuid + `</UDN>`)
	b.WriteString(`<dlna:X_DLNADOC>DMR-1.50</dlna:X_DLNADOC>`)
	b.WriteString(`<serviceList>`)
	b.WriteString(`<service><serviceType>` + dlnaAVT + `</serviceType><serviceId>urn:upnp-org:serviceId:AVTransport</serviceId><SCPDURL>/dlna/avt/scpd.xml</SCPDURL><controlURL>/dlna/avt/control</controlURL><eventSubURL>/dlna/avt/event</eventSubURL></service>`)
	b.WriteString(`<service><serviceType>` + dlnaRCS + `</serviceType><serviceId>urn:upnp-org:serviceId:RenderingControl</serviceId><SCPDURL>/dlna/rc/scpd.xml</SCPDURL><controlURL>/dlna/rc/control</controlURL><eventSubURL>/dlna/rc/event</eventSubURL></service>`)
	b.WriteString(`<service><serviceType>` + dlnaCMS + `</serviceType><serviceId>urn:upnp-org:serviceId:ConnectionManager</serviceId><SCPDURL>/dlna/cms/scpd.xml</SCPDURL><controlURL>/dlna/cms/control</controlURL><eventSubURL>/dlna/cms/event</eventSubURL></service>`)
	b.WriteString(`</serviceList>`)
	b.WriteString(`<iconList><icon><mimetype>image/png</mimetype><width>128</width><height>128</height><depth>32</depth><url>/dlna/icon.png</url></icon></iconList>`)
	b.WriteString(`</device></root>`)
	return []byte(b.String())
}

// ---- SCPD（服务描述） ----

const dlnaAVTSCPD = `<?xml version="1.0" encoding="utf-8"?>
<scpd xmlns="urn:schemas-upnp-org:service-1-0">
<specVersion><major>1</major><minor>0</minor></specVersion>
<actionList>
<action><name>SetAVTransportURI</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>CurrentURI</name><direction>in</direction><relatedStateVariable>AVTransportURI</relatedStateVariable></argument><argument><name>CurrentURIMetaData</name><direction>in</direction><relatedStateVariable>AVTransportURIMetaData</relatedStateVariable></argument></argumentList></action>
<action><name>SetNextAVTransportURI</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>NextURI</name><direction>in</direction><relatedStateVariable>NextAVTransportURI</relatedStateVariable></argument><argument><name>NextURIMetaData</name><direction>in</direction><relatedStateVariable>NextAVTransportURIMetaData</relatedStateVariable></argument></argumentList></action>
<action><name>GetMediaInfo</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>NrTracks</name><direction>out</direction><relatedStateVariable>NumberOfTracks</relatedStateVariable></argument><argument><name>MediaDuration</name><direction>out</direction><relatedStateVariable>CurrentMediaDuration</relatedStateVariable></argument><argument><name>CurrentURI</name><direction>out</direction><relatedStateVariable>AVTransportURI</relatedStateVariable></argument><argument><name>CurrentURIMetaData</name><direction>out</direction><relatedStateVariable>AVTransportURIMetaData</relatedStateVariable></argument><argument><name>NextURI</name><direction>out</direction><relatedStateVariable>NextAVTransportURI</relatedStateVariable></argument><argument><name>NextURIMetaData</name><direction>out</direction><relatedStateVariable>NextAVTransportURIMetaData</relatedStateVariable></argument><argument><name>PlayMedium</name><direction>out</direction><relatedStateVariable>PlaybackStorageMedium</relatedStateVariable></argument><argument><name>RecordMedium</name><direction>out</direction><relatedStateVariable>RecordStorageMedium</relatedStateVariable></argument><argument><name>WriteStatus</name><direction>out</direction><relatedStateVariable>RecordMediumWriteStatus</relatedStateVariable></argument></argumentList></action>
<action><name>GetTransportInfo</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>CurrentTransportState</name><direction>out</direction><relatedStateVariable>TransportState</relatedStateVariable></argument><argument><name>CurrentTransportStatus</name><direction>out</direction><relatedStateVariable>TransportStatus</relatedStateVariable></argument><argument><name>CurrentSpeed</name><direction>out</direction><relatedStateVariable>TransportPlaySpeed</relatedStateVariable></argument></argumentList></action>
<action><name>GetPositionInfo</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>Track</name><direction>out</direction><relatedStateVariable>CurrentTrack</relatedStateVariable></argument><argument><name>TrackDuration</name><direction>out</direction><relatedStateVariable>CurrentTrackDuration</relatedStateVariable></argument><argument><name>TrackMetaData</name><direction>out</direction><relatedStateVariable>CurrentTrackMetaData</relatedStateVariable></argument><argument><name>TrackURI</name><direction>out</direction><relatedStateVariable>CurrentTrackURI</relatedStateVariable></argument><argument><name>RelTime</name><direction>out</direction><relatedStateVariable>RelativeTimePosition</relatedStateVariable></argument><argument><name>AbsTime</name><direction>out</direction><relatedStateVariable>AbsoluteTimePosition</relatedStateVariable></argument><argument><name>RelCount</name><direction>out</direction><relatedStateVariable>RelativeCounterPosition</relatedStateVariable></argument><argument><name>AbsCount</name><direction>out</direction><relatedStateVariable>AbsoluteCounterPosition</relatedStateVariable></argument></argumentList></action>
<action><name>GetDeviceCapabilities</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>PlayMedia</name><direction>out</direction><relatedStateVariable>PossiblePlaybackStorageMedia</relatedStateVariable></argument><argument><name>RecMedia</name><direction>out</direction><relatedStateVariable>PossibleRecordStorageMedia</relatedStateVariable></argument><argument><name>RecQualityModes</name><direction>out</direction><relatedStateVariable>PossibleRecordQualityModes</relatedStateVariable></argument></argumentList></action>
<action><name>GetTransportSettings</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>PlayMode</name><direction>out</direction><relatedStateVariable>CurrentPlayMode</relatedStateVariable></argument><argument><name>RecQualityMode</name><direction>out</direction><relatedStateVariable>CurrentRecordQualityMode</relatedStateVariable></argument></argumentList></action>
<action><name>Stop</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument></argumentList></action>
<action><name>Play</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>Speed</name><direction>in</direction><relatedStateVariable>TransportPlaySpeed</relatedStateVariable></argument></argumentList></action>
<action><name>Pause</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument></argumentList></action>
<action><name>Seek</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>Unit</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_SeekMode</relatedStateVariable></argument><argument><name>Target</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_SeekTarget</relatedStateVariable></argument></argumentList></action>
<action><name>Next</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument></argumentList></action>
<action><name>Previous</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument></argumentList></action>
<action><name>GetCurrentTransportActions</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>Actions</name><direction>out</direction><relatedStateVariable>CurrentTransportActions</relatedStateVariable></argument></argumentList></action>
<action><name>SetPlayMode</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>NewPlayMode</name><direction>in</direction><relatedStateVariable>CurrentPlayMode</relatedStateVariable></argument></argumentList></action>
</actionList>
<serviceStateTable>
<stateVariable sendEvents="no"><name>TransportState</name><dataType>string</dataType><allowedValueList><allowedValue>NO_MEDIA_PRESENT</allowedValue><allowedValue>STOPPED</allowedValue><allowedValue>PLAYING</allowedValue><allowedValue>PAUSED_PLAYBACK</allowedValue><allowedValue>TRANSITIONING</allowedValue></allowedValueList></stateVariable>
<stateVariable sendEvents="no"><name>TransportStatus</name><dataType>string</dataType><allowedValueList><allowedValue>OK</allowedValue><allowedValue>ERROR_OCCURRED</allowedValue></allowedValueList></stateVariable>
<stateVariable sendEvents="no"><name>PlaybackStorageMedium</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>RecordStorageMedium</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>PossiblePlaybackStorageMedia</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>PossibleRecordStorageMedia</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>CurrentPlayMode</name><dataType>string</dataType><defaultValue>NORMAL</defaultValue><allowedValueList><allowedValue>NORMAL</allowedValue></allowedValueList></stateVariable>
<stateVariable sendEvents="no"><name>TransportPlaySpeed</name><dataType>string</dataType><allowedValueList><allowedValue>1</allowedValue></allowedValueList></stateVariable>
<stateVariable sendEvents="no"><name>RecordMediumWriteStatus</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>CurrentRecordQualityMode</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>PossibleRecordQualityModes</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>NumberOfTracks</name><dataType>ui4</dataType></stateVariable>
<stateVariable sendEvents="no"><name>CurrentTrack</name><dataType>ui4</dataType></stateVariable>
<stateVariable sendEvents="no"><name>CurrentTrackDuration</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>CurrentMediaDuration</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>CurrentTrackMetaData</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>CurrentTrackURI</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>AVTransportURI</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>AVTransportURIMetaData</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>NextAVTransportURI</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>NextAVTransportURIMetaData</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>RelativeTimePosition</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>AbsoluteTimePosition</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>RelativeCounterPosition</name><dataType>i4</dataType></stateVariable>
<stateVariable sendEvents="no"><name>AbsoluteCounterPosition</name><dataType>i4</dataType></stateVariable>
<stateVariable sendEvents="no"><name>CurrentTransportActions</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="yes"><name>LastChange</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_SeekMode</name><dataType>string</dataType><allowedValueList><allowedValue>REL_TIME</allowedValue><allowedValue>ABS_TIME</allowedValue><allowedValue>TRACK_NR</allowedValue></allowedValueList></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_SeekTarget</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_InstanceID</name><dataType>ui4</dataType></stateVariable>
</serviceStateTable>
</scpd>`

const dlnaRCSPCD = `<?xml version="1.0" encoding="utf-8"?>
<scpd xmlns="urn:schemas-upnp-org:service-1-0">
<specVersion><major>1</major><minor>0</minor></specVersion>
<actionList>
<action><name>ListPresets</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>CurrentPresetNameList</name><direction>out</direction><relatedStateVariable>PresetNameList</relatedStateVariable></argument></argumentList></action>
<action><name>SelectPreset</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>PresetName</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_PresetName</relatedStateVariable></argument></argumentList></action>
<action><name>GetMute</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>Channel</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_Channel</relatedStateVariable></argument><argument><name>CurrentMute</name><direction>out</direction><relatedStateVariable>Mute</relatedStateVariable></argument></argumentList></action>
<action><name>SetMute</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>Channel</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_Channel</relatedStateVariable></argument><argument><name>DesiredMute</name><direction>in</direction><relatedStateVariable>Mute</relatedStateVariable></argument></argumentList></action>
<action><name>GetVolume</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>Channel</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_Channel</relatedStateVariable></argument><argument><name>CurrentVolume</name><direction>out</direction><relatedStateVariable>Volume</relatedStateVariable></argument></argumentList></action>
<action><name>SetVolume</name><argumentList><argument><name>InstanceID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_InstanceID</relatedStateVariable></argument><argument><name>Channel</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_Channel</relatedStateVariable></argument><argument><name>DesiredVolume</name><direction>in</direction><relatedStateVariable>Volume</relatedStateVariable></argument></argumentList></action>
</actionList>
<serviceStateTable>
<stateVariable sendEvents="no"><name>PresetNameList</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="yes"><name>LastChange</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>Mute</name><dataType>boolean</dataType></stateVariable>
<stateVariable sendEvents="no"><name>Volume</name><dataType>ui2</dataType><allowedValueRange><minimum>0</minimum><maximum>100</maximum><step>1</step></allowedValueRange></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_Channel</name><dataType>string</dataType><allowedValueList><allowedValue>Master</allowedValue></allowedValueList></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_InstanceID</name><dataType>ui4</dataType></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_PresetName</name><dataType>string</dataType><allowedValueList><allowedValue>FactoryDefaults</allowedValue></allowedValueList></stateVariable>
</serviceStateTable>
</scpd>`

const dlnaCMSCPD = `<?xml version="1.0" encoding="utf-8"?>
<scpd xmlns="urn:schemas-upnp-org:service-1-0">
<specVersion><major>1</major><minor>0</minor></specVersion>
<actionList>
<action><name>GetProtocolInfo</name><argumentList><argument><name>Source</name><direction>out</direction><relatedStateVariable>SourceProtocolInfo</relatedStateVariable></argument><argument><name>Sink</name><direction>out</direction><relatedStateVariable>SinkProtocolInfo</relatedStateVariable></argument></argumentList></action>
<action><name>GetCurrentConnectionIDs</name><argumentList><argument><name>ConnectionIDs</name><direction>out</direction><relatedStateVariable>CurrentConnectionIDs</relatedStateVariable></argument></argumentList></action>
<action><name>GetCurrentConnectionInfo</name><argumentList><argument><name>ConnectionID</name><direction>in</direction><relatedStateVariable>A_ARG_TYPE_ConnectionID</relatedStateVariable></argument><argument><name>RcsID</name><direction>out</direction><relatedStateVariable>A_ARG_TYPE_RcsID</relatedStateVariable></argument><argument><name>AVTransportID</name><direction>out</direction><relatedStateVariable>A_ARG_TYPE_AVTransportID</relatedStateVariable></argument><argument><name>ProtocolInfo</name><direction>out</direction><relatedStateVariable>A_ARG_TYPE_ProtocolInfo</relatedStateVariable></argument><argument><name>PeerConnectionManager</name><direction>out</direction><relatedStateVariable>A_ARG_TYPE_ConnectionManager</relatedStateVariable></argument><argument><name>PeerConnectionID</name><direction>out</direction><relatedStateVariable>A_ARG_TYPE_ConnectionID</relatedStateVariable></argument><argument><name>Direction</name><direction>out</direction><relatedStateVariable>A_ARG_TYPE_Direction</relatedStateVariable></argument><argument><name>Status</name><direction>out</direction><relatedStateVariable>A_ARG_TYPE_ConnectionStatus</relatedStateVariable></argument></argumentList></action>
</actionList>
<serviceStateTable>
<stateVariable sendEvents="yes"><name>SourceProtocolInfo</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="yes"><name>SinkProtocolInfo</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>CurrentConnectionIDs</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_ConnectionID</name><dataType>i4</dataType></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_ConnectionManager</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_Direction</name><dataType>string</dataType><allowedValueList><allowedValue>Input</allowedValue><allowedValue>Output</allowedValue></allowedValueList></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_ProtocolInfo</name><dataType>string</dataType></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_ConnectionStatus</name><dataType>string</dataType><allowedValueList><allowedValue>OK</allowedValue><allowedValue>ContentFormatMismatch</allowedValue><allowedValue>InsufficientBandwidth</allowedValue><allowedValue>UnreliableChannel</allowedValue><allowedValue>Unknown</allowedValue></allowedValueList></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_AVTransportID</name><dataType>i4</dataType></stateVariable>
<stateVariable sendEvents="no"><name>A_ARG_TYPE_RcsID</name><dataType>i4</dataType></stateVariable>
</serviceStateTable>
</scpd>`

// ---- SOAP 基础 ----

type dlnaFault struct {
	code int
	desc string
}

func dlnaSOAPFaultBytes(code int, desc string) []byte {
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail><UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>%d</errorCode><errorDescription>%s</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>`, code, xmlEsc(desc)))
}

func writeDLNASOAPFault(w http.ResponseWriter, f *dlnaFault) {
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write(dlnaSOAPFaultBytes(f.code, f.desc))
}

func writeDLNASOAPOK(w http.ResponseWriter, service, action string, fields [][2]string) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:`)
	b.WriteString(action)
	b.WriteString(`Response xmlns:u="`)
	b.WriteString(service)
	b.WriteString(`">`)
	for _, f := range fields {
		b.WriteString("<" + f[0] + ">" + xmlEsc(f[1]) + "</" + f[0] + ">")
	}
	b.WriteString("</u:" + action + "Response></s:Body></s:Envelope>")
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, b.String())
}

// dlnaParseSOAP 从 SOAPAction 头（或 XML 正文）提取动作名与参数表。
func dlnaParseSOAP(r *http.Request, body []byte) (string, map[string]string, error) {
	args := map[string]string{}
	action := ""
	if h := strings.TrimSpace(r.Header.Get("SOAPAction")); h != "" {
		h = strings.Trim(h, `"' `)
		if i := strings.LastIndexAny(h, "#:"); i >= 0 {
			action = h[i+1:]
		}
	}
	dec := xml.NewDecoder(bytes.NewReader(body))
	var stack []string
	depth := 0
	actionDepth := 0
	argName := ""
	argDepth := 0
	var argVal strings.Builder
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			stack = append(stack, t.Name.Local)
			if actionDepth == 0 && len(stack) == 3 && stack[0] == "Envelope" && stack[1] == "Body" {
				actionDepth = depth
				if action == "" {
					action = t.Name.Local
				}
			}
			if actionDepth > 0 && depth == actionDepth+1 && argName == "" {
				argName = t.Name.Local
				argDepth = depth
				argVal.Reset()
			}
		case xml.CharData:
			if argName != "" {
				argVal.Write(t)
			}
		case xml.EndElement:
			if argName != "" && depth == argDepth {
				args[argName] = argVal.String()
				argName = ""
				argDepth = 0
			}
			if depth > 0 {
				depth--
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			}
		}
	}
	if action == "" {
		return "", args, errors.New("缺少 SOAP 动作名")
	}
	return action, args, nil
}

func (d *dlnaService) readSOAPBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeDLNASOAPFault(w, &dlnaFault{402, "Invalid Args"})
		return nil, false
	}
	return body, true
}

// ---- AVTransport ----

func (d *dlnaService) handleAVT(w http.ResponseWriter, r *http.Request) {
	body, ok := d.readSOAPBody(w, r)
	if !ok {
		return
	}
	action, args, err := dlnaParseSOAP(r, body)
	if err != nil {
		writeDLNASOAPFault(w, &dlnaFault{402, "Invalid Args"})
		return
	}
	var fields [][2]string
	var fault *dlnaFault
	changed := false
	now := time.Now()

	switch action {
	case "SetAVTransportURI":
		rawURI := strings.TrimSpace(args["CurrentURI"])
		metaRaw := args["CurrentURIMetaData"]
		if rawURI == "" {
			d.mu.Lock()
			d.state = "stopped"
			d.uri, d.title, d.artist, d.album, d.mime, d.kind, d.metaRaw = "", "", "", "", "", "", ""
			d.posBase, d.posAt, d.duration = 0, time.Time{}, 0
			d.rev++
			d.updated = now
			d.mu.Unlock()
			changed = true
			break
		}
		u, uerr := url.Parse(rawURI)
		if uerr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			fault = &dlnaFault{714, "Illegal MIME-type"}
			break
		}
		md := parseDIDLMetadata(metaRaw)
		mime := normalizeDLNAMime(md.Mime, rawURI)
		kind := dlnaKindFor(mime, rawURI, md.Class)
		title := strings.TrimSpace(md.Title)
		if title == "" {
			title = dlnaTitleFromURI(rawURI)
		}
		if title == "" {
			title = "手机投屏内容"
		}
		d.mu.Lock()
		d.uri, d.title, d.artist, d.album = rawURI, title, md.Artist, md.Album
		d.mime, d.kind, d.metaRaw = mime, kind, metaRaw
		d.state = "stopped"
		d.posBase, d.posAt = 0, time.Time{}
		d.duration = md.Duration
		d.seekSeq, d.seekPos = 0, 0
		d.rev++
		d.updated = now
		d.mu.Unlock()
		changed = true

	case "Play":
		d.mu.Lock()
		if d.uri == "" {
			d.mu.Unlock()
			fault = &dlnaFault{701, "Transition not available"}
			break
		}
		if d.state != "playing" {
			if d.state == "stopped" {
				d.posBase = 0
			} else {
				d.posBase = d.positionLocked(now)
			}
			d.state = "playing"
			d.posAt = now
			d.rev++
			d.updated = now
			changed = true
		}
		d.mu.Unlock()

	case "Pause":
		d.mu.Lock()
		if d.uri == "" {
			d.mu.Unlock()
			fault = &dlnaFault{701, "Transition not available"}
			break
		}
		if d.state == "playing" {
			d.posBase = d.positionLocked(now)
			d.state = "paused"
			d.posAt = now
			d.rev++
			d.updated = now
			changed = true
		}
		d.mu.Unlock()

	case "Stop":
		d.mu.Lock()
		if d.uri != "" || d.state != "stopped" {
			d.state = "stopped"
			d.uri, d.title, d.artist, d.album, d.mime, d.kind, d.metaRaw = "", "", "", "", "", "", ""
			d.posBase, d.posAt, d.duration = 0, time.Time{}, 0
			d.seekSeq, d.seekPos = 0, 0
			d.rev++
			d.updated = now
			changed = true
		}
		d.mu.Unlock()

	case "Seek":
		unit := strings.ToUpper(strings.TrimSpace(args["Unit"]))
		target := strings.TrimSpace(args["Target"])
		if unit != "REL_TIME" && unit != "ABS_TIME" {
			fault = &dlnaFault{710, "Seek mode not supported"}
			break
		}
		sec, perr := parseDLNATime(target)
		if perr != nil {
			fault = &dlnaFault{711, "Illegal seek target"}
			break
		}
		d.mu.Lock()
		if d.uri == "" {
			d.mu.Unlock()
			fault = &dlnaFault{701, "Transition not available"}
			break
		}
		if sec < 0 {
			sec = 0
		}
		if d.duration > 0 && sec > d.duration {
			sec = d.duration
		}
		d.posBase = sec
		d.posAt = now
		d.seekSeq++
		d.seekPos = sec
		d.rev++
		d.updated = now
		d.mu.Unlock()
		changed = true

	case "GetTransportInfo":
		d.mu.Lock()
		st := dlnaTransportState(d.state, d.uri)
		d.mu.Unlock()
		fields = [][2]string{
			{"CurrentTransportState", st},
			{"CurrentTransportStatus", "OK"},
			{"CurrentSpeed", "1"},
		}

	case "GetPositionInfo":
		d.mu.Lock()
		track := "0"
		if d.uri != "" {
			track = "1"
		}
		pos := d.positionLocked(now)
		dur := d.duration
		uri := d.uri
		d.mu.Unlock()
		fields = [][2]string{
			{"Track", track},
			{"TrackDuration", formatDLNATime(dur)},
			{"TrackMetaData", ""},
			{"TrackURI", uri},
			{"RelTime", formatDLNATime(pos)},
			{"AbsTime", formatDLNATime(pos)},
			{"RelCount", "2147483647"},
			{"AbsCount", "2147483647"},
		}

	case "GetMediaInfo":
		d.mu.Lock()
		tracks, uri, dur, meta := "0", "", d.duration, d.metaRaw
		if d.uri != "" {
			tracks, uri = "1", d.uri
		}
		d.mu.Unlock()
		fields = [][2]string{
			{"NrTracks", tracks},
			{"MediaDuration", formatDLNATime(dur)},
			{"CurrentURI", uri},
			{"CurrentURIMetaData", meta},
			{"NextURI", ""},
			{"NextURIMetaData", ""},
			{"PlayMedium", "NETWORK"},
			{"RecordMedium", "NOT_IMPLEMENTED"},
			{"WriteStatus", "NOT_IMPLEMENTED"},
		}

	case "GetDeviceCapabilities":
		fields = [][2]string{
			{"PlayMedia", "NETWORK"},
			{"RecMedia", "NOT_IMPLEMENTED"},
			{"RecQualityModes", "NOT_IMPLEMENTED"},
		}

	case "GetTransportSettings":
		fields = [][2]string{
			{"PlayMode", "NORMAL"},
			{"RecQualityMode", "NOT_IMPLEMENTED"},
		}

	case "GetCurrentTransportActions":
		d.mu.Lock()
		acts := dlnaTransportActions(d.state, d.uri)
		d.mu.Unlock()
		fields = [][2]string{{"Actions", acts}}

	case "SetPlayMode", "SetNextAVTransportURI":
		// 接收并忽略：单曲播放模式足够满足手机端投屏。

	case "Next", "Previous":
		fault = &dlnaFault{701, "Transition not available"}

	default:
		fault = &dlnaFault{401, "Invalid Action"}
	}

	if fault != nil {
		writeDLNASOAPFault(w, fault)
	} else {
		writeDLNASOAPOK(w, dlnaAVT, action, fields)
	}
	if changed {
		d.emit()
	}
}

func dlnaTransportState(state, uri string) string {
	if uri == "" {
		return "NO_MEDIA_PRESENT"
	}
	switch state {
	case "playing":
		return "PLAYING"
	case "paused":
		return "PAUSED_PLAYBACK"
	default:
		return "STOPPED"
	}
}

func dlnaTransportActions(state, uri string) string {
	if uri == "" {
		return ""
	}
	switch state {
	case "playing":
		return "Pause,Stop,Seek"
	case "paused":
		return "Play,Stop,Seek"
	default:
		return "Play,Stop,Seek"
	}
}

// ---- RenderingControl ----

func (d *dlnaService) handleRC(w http.ResponseWriter, r *http.Request) {
	body, ok := d.readSOAPBody(w, r)
	if !ok {
		return
	}
	action, args, err := dlnaParseSOAP(r, body)
	if err != nil {
		writeDLNASOAPFault(w, &dlnaFault{402, "Invalid Args"})
		return
	}
	var fields [][2]string
	var fault *dlnaFault
	changed := false
	switch action {
	case "GetVolume":
		d.mu.Lock()
		v := d.volume
		d.mu.Unlock()
		fields = [][2]string{{"CurrentVolume", strconv.Itoa(v)}}
	case "SetVolume":
		v, perr := strconv.Atoi(strings.TrimSpace(args["DesiredVolume"]))
		if perr != nil {
			fault = &dlnaFault{402, "Invalid Args"}
			break
		}
		v = clampInt(v, 0, 100)
		d.mu.Lock()
		if d.volume != v {
			d.volume = v
			if v > 0 {
				d.muted = false
			}
			d.rev++
			d.updated = time.Now()
			changed = true
		}
		d.mu.Unlock()
	case "GetMute":
		d.mu.Lock()
		m := d.muted
		d.mu.Unlock()
		if m {
			fields = [][2]string{{"CurrentMute", "1"}}
		} else {
			fields = [][2]string{{"CurrentMute", "0"}}
		}
	case "SetMute":
		raw := strings.ToLower(strings.TrimSpace(args["DesiredMute"]))
		m := raw == "1" || raw == "true" || raw == "yes"
		d.mu.Lock()
		if d.muted != m {
			d.muted = m
			d.rev++
			d.updated = time.Now()
			changed = true
		}
		d.mu.Unlock()
	case "ListPresets":
		fields = [][2]string{{"CurrentPresetNameList", "FactoryDefaults"}}
	case "SelectPreset":
		// 接受并忽略
	default:
		fault = &dlnaFault{401, "Invalid Action"}
	}
	if fault != nil {
		writeDLNASOAPFault(w, fault)
	} else {
		writeDLNASOAPOK(w, dlnaRCS, action, fields)
	}
	if changed {
		d.emit()
	}
}

// ---- ConnectionManager ----

func (d *dlnaService) handleCMS(w http.ResponseWriter, r *http.Request) {
	body, ok := d.readSOAPBody(w, r)
	if !ok {
		return
	}
	action, _, err := dlnaParseSOAP(r, body)
	if err != nil {
		writeDLNASOAPFault(w, &dlnaFault{402, "Invalid Args"})
		return
	}
	switch action {
	case "GetProtocolInfo":
		writeDLNASOAPOK(w, dlnaCMS, action, [][2]string{
			{"Source", ""},
			{"Sink", dlnaSinkProtocolInfo},
		})
	case "GetCurrentConnectionIDs":
		writeDLNASOAPOK(w, dlnaCMS, action, [][2]string{{"ConnectionIDs", "0"}})
	case "GetCurrentConnectionInfo":
		writeDLNASOAPOK(w, dlnaCMS, action, [][2]string{
			{"RcsID", "0"},
			{"AVTransportID", "0"},
			{"ProtocolInfo", ""},
			{"PeerConnectionManager", ""},
			{"PeerConnectionID", "-1"},
			{"Direction", "Input"},
			{"Status", "OK"},
		})
	default:
		writeDLNASOAPFault(w, &dlnaFault{401, "Invalid Action"})
	}
}

// ---- 时间与元数据解析 ----

func formatDLNATime(sec float64) string {
	if sec < 0 || sec != sec { // NaN
		sec = 0
	}
	total := int(sec + 0.5)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	return fmt.Sprintf("%d:%02d:%02d", h, m, s)
}

func parseDLNATime(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("empty time")
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		return v, nil
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, errors.New("bad time")
	}
	var h, m int
	var sec float64
	var err error
	if len(parts) == 3 {
		h, err = strconv.Atoi(parts[0])
		if err != nil {
			return 0, err
		}
		m, err = strconv.Atoi(parts[1])
		if err != nil {
			return 0, err
		}
		sec, err = strconv.ParseFloat(parts[2], 64)
		if err != nil {
			return 0, err
		}
	} else {
		m, err = strconv.Atoi(parts[0])
		if err != nil {
			return 0, err
		}
		sec, err = strconv.ParseFloat(parts[1], 64)
		if err != nil {
			return 0, err
		}
	}
	if h < 0 || m < 0 || sec < 0 {
		return 0, errors.New("negative time")
	}
	return float64(h*3600+m*60) + sec, nil
}

type didlMetadata struct {
	Title    string
	Artist   string
	Album    string
	Class    string
	Mime     string
	Duration float64
}

func mimeFromProtocolInfo(pi string) string {
	parts := strings.Split(pi, ":")
	if len(parts) < 3 {
		return ""
	}
	m := strings.ToLower(strings.TrimSpace(parts[2]))
	if m == "" || m == "*" {
		return ""
	}
	return m
}

// parseDIDLMetadata 解析手机发来的 DIDL-Lite 元数据（标题、艺人、专辑、类型、时长等）。
// 解析失败不报错，退回用 URL 推断标题。
func parseDIDLMetadata(raw string) didlMetadata {
	var md didlMetadata
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.Contains(raw, "<") {
		return md
	}
	dec := xml.NewDecoder(strings.NewReader(raw))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "title":
			var s string
			if dec.DecodeElement(&s, &se) == nil && md.Title == "" {
				md.Title = strings.TrimSpace(s)
			}
		case "artist", "creator":
			var s string
			if dec.DecodeElement(&s, &se) == nil && md.Artist == "" {
				md.Artist = strings.TrimSpace(s)
			}
		case "album":
			var s string
			if dec.DecodeElement(&s, &se) == nil && md.Album == "" {
				md.Album = strings.TrimSpace(s)
			}
		case "class":
			var s string
			if dec.DecodeElement(&s, &se) == nil && md.Class == "" {
				md.Class = strings.TrimSpace(s)
			}
		case "res":
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "protocolInfo":
					if md.Mime == "" {
						md.Mime = mimeFromProtocolInfo(a.Value)
					}
				case "duration":
					if md.Duration == 0 {
						if sec, err := parseDLNATime(a.Value); err == nil {
							md.Duration = sec
						}
					}
				}
			}
			var skip string
			_ = dec.DecodeElement(&skip, &se)
		}
	}
	return md
}

var dlnaMimeByExt = map[string]string{
	".mp4":  "video/mp4",
	".m4v":  "video/mp4",
	".mov":  "video/quicktime",
	".webm": "video/webm",
	".mkv":  "video/x-matroska",
	".3gp":  "video/3gpp",
	".ts":   "video/mp2t",
	".avi":  "video/x-msvideo",
	".flv":  "video/x-flv",
	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".aac":  "audio/aac",
	".flac": "audio/flac",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".opus": "audio/ogg",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".webp": "image/webp",
	".bmp":  "image/bmp",
}

func dlnaExt(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}
	return strings.ToLower(path.Ext(u.Path))
}

func normalizeDLNAMime(mime, uri string) string {
	m := strings.ToLower(strings.TrimSpace(mime))
	if i := strings.IndexByte(m, ';'); i >= 0 {
		m = strings.TrimSpace(m[:i])
	}
	if m != "" && m != "*" && m != "application/octet-stream" && m != "video/*" && m != "audio/*" && m != "image/*" {
		return m
	}
	if v := dlnaMimeByExt[dlnaExt(uri)]; v != "" {
		return v
	}
	if strings.HasPrefix(m, "video/") {
		return m
	}
	return m
}

func dlnaKindFor(mime, uri, class string) string {
	c := strings.ToLower(class)
	if strings.Contains(c, "videoitem") {
		return "video"
	}
	if strings.Contains(c, "audioitem") || strings.Contains(c, "music") {
		return "audio"
	}
	if strings.Contains(c, "imageitem") {
		return "image"
	}
	m := strings.ToLower(mime)
	switch {
	case strings.HasPrefix(m, "video/"):
		return "video"
	case strings.HasPrefix(m, "audio/"):
		return "audio"
	case strings.HasPrefix(m, "image/"):
		return "image"
	}
	if e := dlnaExt(uri); e != "" {
		if mm := dlnaMimeByExt[e]; mm != "" {
			switch {
			case strings.HasPrefix(mm, "audio/"):
				return "audio"
			case strings.HasPrefix(mm, "image/"):
				return "image"
			}
		}
	}
	return "video"
}

func dlnaTitleFromURI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	base := path.Base(u.Path)
	if base == "." || base == "/" || base == "" {
		for _, k := range []string{"file", "name", "title"} {
			if v := strings.TrimSpace(u.Query().Get(k)); v != "" {
				if dec, err := url.PathUnescape(v); err == nil {
					base = dec
				} else {
					base = v
				}
				break
			}
		}
	}
	if dec, err := url.PathUnescape(base); err == nil {
		base = dec
	}
	return strings.TrimSpace(base)
}

// ---- GENA 事件订阅（可选但兼容需要事件推送的投屏 App） ----

func extractCallbackURL(cb string) string {
	i := strings.IndexByte(cb, '<')
	j := strings.IndexByte(cb, '>')
	if i < 0 || j <= i {
		return ""
	}
	u := strings.TrimSpace(cb[i+1 : j])
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
		return ""
	}
	return u
}

func (d *dlnaService) handleEventing(w http.ResponseWriter, r *http.Request, service string) {
	switch r.Method {
	case "SUBSCRIBE":
		sid := strings.TrimSpace(r.Header.Get("SID"))
		d.mu.Lock()
		if sid != "" {
			sub, ok := d.subs[sid]
			if !ok || sub.service != service {
				d.mu.Unlock()
				http.Error(w, "Precondition Failed", http.StatusPreconditionFailed)
				return
			}
			sub.expires = time.Now().Add(30 * time.Minute)
			d.mu.Unlock()
			w.Header().Set("SID", sid)
			w.Header().Set("TIMEOUT", "Second-1800")
			w.Header().Set("SERVER", dlnaServerOS()+" UPnP/1.0 Lumferry/"+appVersion)
			w.WriteHeader(http.StatusOK)
			return
		}
		cb := extractCallbackURL(r.Header.Get("CALLBACK"))
		nt := strings.TrimSpace(r.Header.Get("NT"))
		if cb == "" || nt != "upnp:event" {
			d.mu.Unlock()
			http.Error(w, "Precondition Failed", http.StatusPreconditionFailed)
			return
		}
		d.subSeq++
		newSid := "uuid:" + d.uuid + "-" + strconv.Itoa(d.subSeq)
		sub := &dlnaSubscription{sid: newSid, service: service, callback: cb, expires: time.Now().Add(30 * time.Minute)}
		d.subs[newSid] = sub
		d.mu.Unlock()
		w.Header().Set("SID", newSid)
		w.Header().Set("TIMEOUT", "Second-1800")
		w.Header().Set("SERVER", dlnaServerOS()+" UPnP/1.0 Lumferry/"+appVersion)
		w.WriteHeader(http.StatusOK)
		go d.sendGENANotify(sub, true)
	case "UNSUBSCRIBE":
		sid := strings.TrimSpace(r.Header.Get("SID"))
		d.mu.Lock()
		delete(d.subs, sid)
		d.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *dlnaService) notifyEventing(_ map[string]any) {
	d.mu.Lock()
	if len(d.subs) == 0 {
		d.mu.Unlock()
		return
	}
	now := time.Now()
	var out []*dlnaSubscription
	for sid, sub := range d.subs {
		if now.After(sub.expires) {
			delete(d.subs, sid)
			continue
		}
		cp := *sub
		out = append(out, &cp)
	}
	d.mu.Unlock()
	for _, sub := range out {
		go d.sendGENANotify(sub, false)
	}
}

func (d *dlnaService) sendGENANotify(sub *dlnaSubscription, initial bool) {
	snap := d.info()
	seq := uint32(0)
	if !initial {
		d.mu.Lock()
		if live, ok := d.subs[sub.sid]; ok {
			live.seq++
			seq = live.seq
		} else {
			d.mu.Unlock()
			return
		}
		d.mu.Unlock()
	}
	var lastChange string
	if sub.service == dlnaAVT {
		st, _ := snap["state"].(string)
		uri, _ := snap["uri"].(string)
		d.mu.Lock()
		dur := d.duration
		d.mu.Unlock()
		pos, _ := snap["position"].(float64)
		lastChange = fmt.Sprintf(`<Event xmlns="urn:schemas-upnp-org:metadata-1-0/AVT/"><InstanceID val="0"><TransportState val="%s"/>`, dlnaTransportState(st, uri))
		if uri != "" {
			lastChange += fmt.Sprintf(`<CurrentTrackDuration val="%s"/><CurrentTrackURI val="%s"/><AVTransportURI val="%s"/><RelativeTimePosition val="%s"/><CurrentTransportActions val="%s"/>`,
				formatDLNATime(dur), xmlEsc(uri), xmlEsc(uri), formatDLNATime(pos), dlnaTransportActions(st, uri))
		}
		lastChange += `</InstanceID></Event>`
	} else {
		vol, _ := snap["volume"].(int)
		muted := 0
		if m, _ := snap["muted"].(bool); m {
			muted = 1
		}
		lastChange = fmt.Sprintf(`<Event xmlns="urn:schemas-upnp-org:metadata-1-0/RCS/"><InstanceID val="0"><Volume channel="Master" val="%d"/><Mute channel="Master" val="%d"/></InstanceID></Event>`, vol, muted)
	}
	body := `<?xml version="1.0" encoding="utf-8"?><e:propertyset xmlns:e="urn:schemas-upnp-org:event-1-0"><e:property><LastChange>` + xmlEsc(lastChange) + `</LastChange></e:property></e:propertyset>`
	req, err := http.NewRequest("NOTIFY", sub.callback, strings.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("NT", "upnp:event")
	req.Header.Set("NTS", "upnp:propchange")
	req.Header.Set("SID", sub.sid)
	req.Header.Set("SEQ", strconv.FormatUint(uint64(seq), 10))
	req.Header.Set("Connection", "close")
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err == nil && resp != nil {
		_ = resp.Body.Close()
	}
}
