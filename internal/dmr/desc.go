// Package dmr is the UPnP AV MediaRenderer: phones push a URL with
// AVTransport#SetAVTransportURI + Play, and we play it with mpv.
package dmr

import (
	"fmt"

	"github.com/whyun-studio/goodlna/internal/upnp"
)

const (
	DeviceType = "urn:schemas-upnp-org:device:MediaRenderer:1"
	AVTType    = "urn:schemas-upnp-org:service:AVTransport:1"
	RCSType    = "urn:schemas-upnp-org:service:RenderingControl:1"
	CMSType    = "urn:schemas-upnp-org:service:ConnectionManager:1"
	DescPath   = "/dmr/desc.xml"
)

// ServiceTypes are announced over SSDP.
var ServiceTypes = []string{AVTType, RCSType, CMSType}

// Device is the identity of the renderer.
type Device struct {
	UUID         string
	FriendlyName string
	Version      string
}

func (d *Device) descXML() []byte {
	return fmt.Appendf(nil, `<?xml version="1.0" encoding="utf-8"?>
<root xmlns="urn:schemas-upnp-org:device-1-0" xmlns:dlna="urn:schemas-dlna-org:device-1-0">
  <specVersion><major>1</major><minor>0</minor></specVersion>
  <device>
    <deviceType>%s</deviceType>
    <friendlyName>%s</friendlyName>
    <manufacturer>goodlna</manufacturer>
    <modelDescription>goodlna DLNA renderer (mpv)</modelDescription>
    <modelName>goodlna Renderer</modelName>
    <modelNumber>%s</modelNumber>
    <serialNumber>%s</serialNumber>
    <UDN>uuid:%s</UDN>
    <dlna:X_DLNADOC>DMR-1.50</dlna:X_DLNADOC>
    <serviceList>
      <service>
        <serviceType>%s</serviceType>
        <serviceId>urn:upnp-org:serviceId:AVTransport</serviceId>
        <SCPDURL>/dmr/scpd/AVTransport.xml</SCPDURL>
        <controlURL>/dmr/ctl/AVTransport</controlURL>
        <eventSubURL>/dmr/evt/AVTransport</eventSubURL>
      </service>
      <service>
        <serviceType>%s</serviceType>
        <serviceId>urn:upnp-org:serviceId:RenderingControl</serviceId>
        <SCPDURL>/dmr/scpd/RenderingControl.xml</SCPDURL>
        <controlURL>/dmr/ctl/RenderingControl</controlURL>
        <eventSubURL>/dmr/evt/RenderingControl</eventSubURL>
      </service>
      <service>
        <serviceType>%s</serviceType>
        <serviceId>urn:upnp-org:serviceId:ConnectionManager</serviceId>
        <SCPDURL>/dmr/scpd/ConnectionManager.xml</SCPDURL>
        <controlURL>/dmr/ctl/ConnectionManager</controlURL>
        <eventSubURL>/dmr/evt/ConnectionManager</eventSubURL>
      </service>
    </serviceList>
  </device>
</root>
`, DeviceType, upnp.Escape(d.FriendlyName), d.Version, d.UUID[:8], d.UUID, AVTType, RCSType, CMSType)
}

func arg(name, dir, rel string) string {
	return `<argument><name>` + name + `</name><direction>` + dir + `</direction><relatedStateVariable>` + rel + `</relatedStateVariable></argument>`
}

func action(name string, args ...string) string {
	s := `<action><name>` + name + `</name><argumentList>`
	for _, a := range args {
		s += a
	}
	return s + `</argumentList></action>`
}

func stateVar(name, typ string, events bool, allowed ...string) string {
	ev := "no"
	if events {
		ev = "yes"
	}
	s := `<stateVariable sendEvents="` + ev + `"><name>` + name + `</name><dataType>` + typ + `</dataType>`
	if len(allowed) > 0 {
		s += `<allowedValueList>`
		for _, a := range allowed {
			s += `<allowedValue>` + a + `</allowedValue>`
		}
		s += `</allowedValueList>`
	}
	return s + `</stateVariable>`
}

func scpd(actions []string, vars []string) []byte {
	s := `<?xml version="1.0" encoding="utf-8"?>` + "\n" +
		`<scpd xmlns="urn:schemas-upnp-org:service-1-0"><specVersion><major>1</major><minor>0</minor></specVersion><actionList>`
	for _, a := range actions {
		s += a
	}
	s += `</actionList><serviceStateTable>`
	for _, v := range vars {
		s += v
	}
	return []byte(s + `</serviceStateTable></scpd>`)
}

var instanceID = arg("InstanceID", "in", "A_ARG_TYPE_InstanceID")

var avtSCPD = scpd([]string{
	action("SetAVTransportURI", instanceID, arg("CurrentURI", "in", "AVTransportURI"), arg("CurrentURIMetaData", "in", "AVTransportURIMetaData")),
	action("GetMediaInfo", instanceID,
		arg("NrTracks", "out", "NumberOfTracks"), arg("MediaDuration", "out", "CurrentMediaDuration"),
		arg("CurrentURI", "out", "AVTransportURI"), arg("CurrentURIMetaData", "out", "AVTransportURIMetaData"),
		arg("NextURI", "out", "NextAVTransportURI"), arg("NextURIMetaData", "out", "NextAVTransportURIMetaData"),
		arg("PlayMedium", "out", "PlaybackStorageMedium"), arg("RecordMedium", "out", "RecordStorageMedium"),
		arg("WriteStatus", "out", "RecordMediumWriteStatus")),
	action("GetTransportInfo", instanceID,
		arg("CurrentTransportState", "out", "TransportState"), arg("CurrentTransportStatus", "out", "TransportStatus"),
		arg("CurrentSpeed", "out", "TransportPlaySpeed")),
	action("GetPositionInfo", instanceID,
		arg("Track", "out", "CurrentTrack"), arg("TrackDuration", "out", "CurrentTrackDuration"),
		arg("TrackMetaData", "out", "CurrentTrackMetaData"), arg("TrackURI", "out", "CurrentTrackURI"),
		arg("RelTime", "out", "RelativeTimePosition"), arg("AbsTime", "out", "AbsoluteTimePosition"),
		arg("RelCount", "out", "RelativeCounterPosition"), arg("AbsCount", "out", "AbsoluteCounterPosition")),
	action("GetDeviceCapabilities", instanceID,
		arg("PlayMedia", "out", "PossiblePlaybackStorageMedia"), arg("RecMedia", "out", "PossibleRecordStorageMedia"),
		arg("RecQualityModes", "out", "PossibleRecordQualityModes")),
	action("GetTransportSettings", instanceID,
		arg("PlayMode", "out", "CurrentPlayMode"), arg("RecQualityMode", "out", "CurrentRecordQualityMode")),
	action("GetCurrentTransportActions", instanceID, arg("Actions", "out", "CurrentTransportActions")),
	action("Stop", instanceID),
	action("Play", instanceID, arg("Speed", "in", "TransportPlaySpeed")),
	action("Pause", instanceID),
	action("Seek", instanceID, arg("Unit", "in", "A_ARG_TYPE_SeekMode"), arg("Target", "in", "A_ARG_TYPE_SeekTarget")),
	action("Next", instanceID),
	action("Previous", instanceID),
}, []string{
	stateVar("TransportState", "string", false, "STOPPED", "PLAYING", "TRANSITIONING", "PAUSED_PLAYBACK", "NO_MEDIA_PRESENT"),
	stateVar("TransportStatus", "string", false, "OK", "ERROR_OCCURRED"),
	stateVar("PlaybackStorageMedium", "string", false, "NONE", "NETWORK"),
	stateVar("RecordStorageMedium", "string", false, "NOT_IMPLEMENTED"),
	stateVar("PossiblePlaybackStorageMedia", "string", false),
	stateVar("PossibleRecordStorageMedia", "string", false),
	stateVar("CurrentPlayMode", "string", false, "NORMAL"),
	stateVar("TransportPlaySpeed", "string", false, "1"),
	stateVar("RecordMediumWriteStatus", "string", false, "NOT_IMPLEMENTED"),
	stateVar("CurrentRecordQualityMode", "string", false, "NOT_IMPLEMENTED"),
	stateVar("PossibleRecordQualityModes", "string", false),
	stateVar("NumberOfTracks", "ui4", false),
	stateVar("CurrentTrack", "ui4", false),
	stateVar("CurrentTrackDuration", "string", false),
	stateVar("CurrentMediaDuration", "string", false),
	stateVar("CurrentTrackMetaData", "string", false),
	stateVar("CurrentTrackURI", "string", false),
	stateVar("AVTransportURI", "string", false),
	stateVar("AVTransportURIMetaData", "string", false),
	stateVar("NextAVTransportURI", "string", false),
	stateVar("NextAVTransportURIMetaData", "string", false),
	stateVar("RelativeTimePosition", "string", false),
	stateVar("AbsoluteTimePosition", "string", false),
	stateVar("RelativeCounterPosition", "i4", false),
	stateVar("AbsoluteCounterPosition", "i4", false),
	stateVar("CurrentTransportActions", "string", false),
	stateVar("LastChange", "string", true),
	stateVar("A_ARG_TYPE_SeekMode", "string", false, "ABS_TIME", "REL_TIME", "TRACK_NR"),
	stateVar("A_ARG_TYPE_SeekTarget", "string", false),
	stateVar("A_ARG_TYPE_InstanceID", "ui4", false),
})

var channel = arg("Channel", "in", "A_ARG_TYPE_Channel")

var rcsSCPD = scpd([]string{
	action("ListPresets", instanceID, arg("CurrentPresetNameList", "out", "PresetNameList")),
	action("SelectPreset", instanceID, arg("PresetName", "in", "A_ARG_TYPE_PresetName")),
	action("GetMute", instanceID, channel, arg("CurrentMute", "out", "Mute")),
	action("SetMute", instanceID, channel, arg("DesiredMute", "in", "Mute")),
	action("GetVolume", instanceID, channel, arg("CurrentVolume", "out", "Volume")),
	action("SetVolume", instanceID, channel, arg("DesiredVolume", "in", "Volume")),
}, []string{
	stateVar("PresetNameList", "string", false),
	stateVar("LastChange", "string", true),
	stateVar("Mute", "boolean", false),
	`<stateVariable sendEvents="no"><name>Volume</name><dataType>ui2</dataType>` +
		`<allowedValueRange><minimum>0</minimum><maximum>100</maximum><step>1</step></allowedValueRange></stateVariable>`,
	stateVar("A_ARG_TYPE_Channel", "string", false, "Master"),
	stateVar("A_ARG_TYPE_InstanceID", "ui4", false),
	stateVar("A_ARG_TYPE_PresetName", "string", false, "FactoryDefaults"),
})

// sinkProtocolInfo lists what we accept. mpv plays nearly anything, so the
// list is broad and ends with a wildcard; some phones only offer to cast when
// the media's mime type appears here.
const sinkProtocolInfo = "http-get:*:video/mp4:*,http-get:*:video/x-matroska:*,http-get:*:video/x-mkv:*," +
	"http-get:*:video/avi:*,http-get:*:video/x-msvideo:*,http-get:*:video/quicktime:*,http-get:*:video/mpeg:*," +
	"http-get:*:video/mp2t:*,http-get:*:video/vnd.dlna.mpeg-tts:*,http-get:*:video/webm:*,http-get:*:video/x-flv:*," +
	"http-get:*:video/x-ms-wmv:*,http-get:*:video/3gpp:*," +
	"http-get:*:application/x-mpegURL:*,http-get:*:application/vnd.apple.mpegurl:*,http-get:*:application/dash+xml:*," +
	"http-get:*:audio/mpeg:*,http-get:*:audio/mp4:*,http-get:*:audio/flac:*,http-get:*:audio/x-flac:*," +
	"http-get:*:audio/aac:*,http-get:*:audio/wav:*,http-get:*:audio/x-wav:*,http-get:*:audio/ogg:*," +
	"http-get:*:image/jpeg:*,http-get:*:image/png:*,http-get:*:image/gif:*,http-get:*:image/webp:*," +
	"http-get:*:*:*"
