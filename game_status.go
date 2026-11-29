package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"time"
)

const maxStatusPacket=64<<10

type GameStatus struct {
	State string `json:"state"`
	Players *int `json:"players"`
	MaxPlayers *int `json:"max_players"`
	Version string `json:"version,omitempty"`
	Map string `json:"map,omitempty"`
}

func appendVarInt(dst []byte,n uint32) []byte {
	for n>=128 {
		dst=append(dst,byte(n&127)|128)
		n>>=7
	}
	return append(dst,byte(n))
}

func readVarInt(r io.ByteReader) (uint32,error) {
	var n uint32
	for i:=0;i<5;i++ {
		b,err:=r.ReadByte()
		if err!=nil { return 0,err }
		if i==4 && b>15 { return 0,errors.New("Некорректный VarInt") }
		n|=uint32(b&127)<<uint(7*i)
		if b&128==0 { return n,nil }
	}
	return 0,errors.New("Слишком длинный VarInt")
}

func mcPacket(data []byte) []byte {
	return append(appendVarInt(nil,uint32(len(data))),data...)
}

func minecraftStatus(port int) (GameStatus,string) {
    conn,err:=net.DialTimeout("tcp4",net.JoinHostPort("127.0.0.1",strconv.Itoa(port)),500*time.Millisecond)
    if err!=nil { return GameStatus{State:"no-response"},"unreachable" }
    defer conn.Close()
    conn.SetDeadline(time.Now().Add(700*time.Millisecond))
    return queryMinecraft(conn,"127.0.0.1",port,^uint32(0)),"reachable"
}

func queryMinecraft(conn net.Conn,host string,port int,protocol uint32) GameStatus {
    g:=GameStatus{State:"no-response"}
    handshake:=appendVarInt([]byte{0},protocol)
    handshake=appendVarInt(handshake,uint32(len(host)))
    handshake=append(handshake,host...)
    handshake=binary.BigEndian.AppendUint16(handshake,uint16(port))
    handshake=append(handshake,1)
    if _,err:=conn.Write(append(mcPacket(handshake),1,0));err!=nil { return g }
    r:=bufio.NewReader(conn)
    n,err:=readVarInt(r)
    if err!=nil || n==0 || n>maxStatusPacket { return g }
    packet:=make([]byte,n)
    if _,err:=io.ReadFull(r,packet);err!=nil { return g }
    g,err=parseMinecraftStatus(packet)
    if err!=nil { return GameStatus{State:"invalid-response"} }
    return g
}

func parseMinecraftStatus(packet []byte) (GameStatus,error) {
	r:=bytes.NewReader(packet)
	id,err:=readVarInt(r)
	if err!=nil || id!=0 { return GameStatus{},errors.New("Некорректный тип пакета") }
	n,err:=readVarInt(r)
	if err!=nil || n!=uint32(r.Len()) || n>maxStatusPacket { return GameStatus{},errors.New("Некорректный размер пакета") }
	data:=make([]byte,n)
	if _,err:=io.ReadFull(r,data);err!=nil { return GameStatus{},err }
	var status struct {
		Version struct { Name string `json:"name"`; Protocol *int `json:"protocol"` } `json:"version"`
		Players struct { Online *int `json:"online"`; Max *int `json:"max"` } `json:"players"`
	}
	if json.Unmarshal(data,&status)!=nil || status.Version.Name=="" || status.Version.Protocol==nil || status.Players.Online==nil || status.Players.Max==nil || *status.Players.Online<0 || *status.Players.Max<0 {
		return GameStatus{},errors.New("Ответ не содержит ожидаемых полей Minecraft")
	}
	return GameStatus{State:"responding",Version:status.Version.Name,Players:status.Players.Online,MaxPlayers:status.Players.Max},nil
}

func cs2Status(port int) GameStatus {
	g:=GameStatus{State:"no-response"}
	conn,err:=net.DialTimeout("udp4",net.JoinHostPort("127.0.0.1",strconv.Itoa(port)),500*time.Millisecond)
	if err!=nil { return g }
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(700*time.Millisecond))
	query:=append([]byte{255,255,255,255,0x54},[]byte("Source Engine Query\x00")...)
	buf:=make([]byte,65535)
	for attempt:=0;attempt<2;attempt++ {
		if _,err:=conn.Write(query);err!=nil { return g }
		n,err:=conn.Read(buf)
		if err!=nil { return g }
		packet:=buf[:n]
		if len(packet)<5 || !bytes.Equal(packet[:4],[]byte{255,255,255,255}) { return GameStatus{State:"invalid-response"} }
		if packet[4]==0x41 && len(packet)==9 && attempt==0 {
			query=append(query,packet[5:9]...)
			continue
		}
		g,err=parseSourceInfo(packet)
		if err!=nil { return GameStatus{State:"invalid-response"} }
		return g
	}
	return g
}

func parseSourceInfo(packet []byte) (GameStatus,error) {
	if len(packet)<6 || !bytes.Equal(packet[:5],[]byte{255,255,255,255,0x49}) {
		return GameStatus{},errors.New("Некорректный ответ A2S_INFO")
	}
	r:=bytes.NewBuffer(packet[6:])
	readString:=func()(string,error){
		s,err:=r.ReadString(0)
		if err!=nil || len(s)>4096 { return "",errors.New("Некорректная строка A2S_INFO") }
		return s[:len(s)-1],nil
	}
	if _,err:=readString();err!=nil { return GameStatus{},err }
	m,err:=readString()
	if err!=nil { return GameStatus{},err }
	for i:=0;i<2;i++ { if _,err:=readString();err!=nil { return GameStatus{},err } }
	if r.Len()<9 { return GameStatus{},errors.New("Неполный ответ A2S_INFO") }
	data:=r.Next(9)
	if binary.LittleEndian.Uint16(data[:2])!=730 { return GameStatus{},errors.New("Ответ другой игры Source") }
	version,err:=readString()
	if err!=nil || version=="" { return GameStatus{},errors.New("Отсутствует версия в ответе A2S_INFO") }
	players,max:=int(data[2]),int(data[3])
	return GameStatus{State:"responding",Map:m,Version:version,Players:&players,MaxPlayers:&max},nil
}
