package main

// Layouts based on HCNetSDK headers and Dimm's nvr.10 implementation (Windows x64).
type nativePreviewInfo struct{
	Channel int32
	Stream,Link uint32
	Window uintptr
	Blocked,Passback uint32
	PreviewMode byte
	StreamID [32]byte
	Proto,Reserved1,Coding byte
	DisplayBuffers uint32
	NPQ,Meta,DataType,Reconnect byte
	Reserved [212]byte
}
type nativeDeviceInfo struct{
	Serial [48]byte
	AlarmIn,AlarmOut,Disk,DeviceType,Analog,StartAnalog,Audio,IPLow,Zero,MainProto,SubProto,Support,Support1,Support2 byte
	DevType uint16
	Support3,MultiProto,StartDigital,StartTalk,IPHigh,Support4,Language,VoiceCount,StartVoice,Support5,Support6,Mirror byte
	StartMirror uint16
	Support7,Res byte
}
type nativeFrameInfo struct{
	Width,Height,Stamp,Type,Rate int32
	Number uint32
}
type nativeDate struct{Year,Month,Day,Hour,Minute,Second uint32}
type nativeStreamInfo struct{Size uint32;ID [32]byte;Channel uint32;Reserved [32]byte}
type nativeVOD struct{
	Size uint32
	Stream nativeStreamInfo
	From,To nativeDate
	Window uintptr
	DrawFrame,VolumeType,VolumeNum,StreamType byte
	FileIndex uint32
	AudioFile,CourseFile,Download,Optimal,Async byte
	Reserved [19]byte
}
