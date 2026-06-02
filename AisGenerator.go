package main

import (
	"bufio"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// стандартная 6-битная таблица AIS
const sixBit = "@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_ !\"#$%&'()*+,-./0123456789:;<=>?"

// кодирование 6-битной строки в обычный текст (обратное)
func encodeSixBit(s string, widthBits int) string {
	var buf strings.Builder
	var val uint32
	bits := 0
	for _, r := range s {
		idx := strings.IndexRune(sixBit, r)
		if idx < 0 {
			idx = 0 // на нераспознанный символ ставим 0
		}
		val = (val << 6) | uint32(idx)
		bits += 6
		for bits >= widthBits {
			bits -= widthBits
			buf.WriteByte(sixBit[(val>>bits)&0x3F])
		}
	}
	if bits > 0 {
		val <<= 6 - bits
		buf.WriteByte(sixBit[val&0x3F])
	}
	return buf.String()
}

// построение битового представления поля (целое число, ширина в битах) и добавление к буферу
func addBits(buf *strings.Builder, value uint64, bits int) {
	for i := bits - 1; i >= 0; i-- {
		if (value>>i)&1 == 1 {
			buf.WriteByte('1')
		} else {
			buf.WriteByte('0')
		}
	}
}

// кодирование бинарной строки в 6-битные символы ASCII-AIS
// возвращает закодированную строку и количество fill bits
func binaryToASCII(bin string) (string, int) {
	rem := (6 - len(bin)%6) % 6
	fillBits := rem
	bin += strings.Repeat("0", rem)

	var result strings.Builder
	for i := 0; i < len(bin); i += 6 {
		val := uint32(0)
		for j := 0; j < 6; j++ {
			val = (val << 1) | uint32(bin[i+j]-'0')
		}
		// преобразуем в символ 6-битной таблицы с добавлением 48 (стандартный NMEA сдвиг)
		b := byte(val) + 48
		if b >= 88 {
			b += 8
		}
		result.WriteByte(b)
	}
	return result.String(), fillBits
}

// вычисление контрольной суммы XOR строки (между '!' и '*')
func nmeaChecksum(sentence string) string {
    var checksum byte
    for i := 0; i < len(sentence); i++ {  // начинаем с 0, а не с 1
        checksum ^= sentence[i]
    }
    return fmt.Sprintf("%02X", checksum)
}

// построение NMEA-предложения AIS
func buildAISMessage(payloadBits string) string {
    encodedPayload, fillBits := binaryToASCII(payloadBits)
    sentence := fmt.Sprintf("AIVDM,1,1,,A,%s,%d", encodedPayload, fillBits)
    checksum := nmeaChecksum(sentence)
    return fmt.Sprintf("!%s*%s\r\n", sentence, checksum)
}

// тип 1 (Position Report)
func type1Payload(mmsi uint32) string {
	var buf strings.Builder
	addBits(&buf, 1, 6)              // message type (1)
	addBits(&buf, 0, 2)              // repeat indicator
	addBits(&buf, uint64(mmsi), 30)  // MMSI
	addBits(&buf, 0, 4)              // navigational status
	addBits(&buf, 0, 8)              // rate of turn
	addBits(&buf, 10, 10)            // SOG (knots*10)
	addBits(&buf, 1, 1)              // position accuracy
	addBits(&buf, uint64(55123456), 28) // longitude (1/10000 min)
	addBits(&buf, uint64(20234567), 27) // latitude (1/10000 min)
	addBits(&buf, 1500, 12)          // COG
	addBits(&buf, 180, 9)            // true heading
	addBits(&buf, 0, 6)              // time stamp
	addBits(&buf, 0, 2)              // maneuver indicator
	addBits(&buf, 0, 3)              // spare
	addBits(&buf, 0, 1)              // RAIM flag
	addBits(&buf, 0, 19)             // radio status
	return buf.String()
}

// тип 4 (Base Station Report)
func type4Payload(mmsi uint32) string {
	var buf strings.Builder
	addBits(&buf, 4, 6)
	addBits(&buf, 0, 2)
	addBits(&buf, uint64(mmsi), 30)
	addBits(&buf, 2024, 14)          // year
	addBits(&buf, 5, 4)              // month
	addBits(&buf, 19, 5)             // day
	addBits(&buf, 10, 5)             // hour
	addBits(&buf, 30, 6)             // minute
	addBits(&buf, 0, 6)              // second
	addBits(&buf, 1, 1)              // position accuracy
	addBits(&buf, uint64(55123456), 28) // long
	addBits(&buf, uint64(20234567), 27) // lat
	addBits(&buf, 0, 4)              // type of EPFD
	addBits(&buf, 0, 10)             // spare
	addBits(&buf, 0, 1)              // RAIM
	addBits(&buf, 0, 19)             // radio status
	return buf.String()
}

// кодирование имени в 6-битные символы (максимум maxChars символов)
func encodeName(name string, maxChars int) string {
	var bits strings.Builder
	for _, r := range name {
		idx := strings.IndexRune(sixBit, r)
		if idx < 0 {
			idx = 0
		}
		for j := 5; j >= 0; j-- {
			bits.WriteByte(byte('0' + ((idx >> j) & 1)))
		}
	}
	// дополняем @ до maxChars*6 бит
	need := maxChars*6 - bits.Len()
	if need > 0 {
		bits.WriteString(strings.Repeat("0", need))
	}
	return bits.String()
}

// тип 5 (Static and Voyage Related Data) — добавляем имя судна
func type5Payload(mmsi uint32, name string) string {
	var buf strings.Builder
	addBits(&buf, 5, 6)              // message type
	addBits(&buf, 0, 2)              // repeat indicator
	addBits(&buf, uint64(mmsi), 30)  // MMSI
	addBits(&buf, 0, 2)              // AIS version
	addBits(&buf, 0, 30)             // IMO number
	addBits(&buf, 0, 42)             // call sign (7*6)
	// имя судна — 120 бит (20 символов по 6 бит)
	nameField := encodeName(name, 20)
	buf.WriteString(nameField)
	addBits(&buf, 0, 8)              // type of ship
	addBits(&buf, 0, 120)            // dimensions
	addBits(&buf, 0, 4)              // EPFD
	addBits(&buf, 0, 6)              // ETA month, day, hour, minute
	addBits(&buf, 0, 6)
	addBits(&buf, 0, 5)
	addBits(&buf, 0, 5)
	addBits(&buf, 0, 8)              // draught
	addBits(&buf, 0, 140)            // destination (20*6)
	addBits(&buf, 0, 1)              // DTE
	addBits(&buf, 0, 1)              // spare
	return buf.String()
}

// тип 21 (Aid to Navigation) — имя навигационного средства
func type21Payload(mmsi uint32, name string) string {
	var buf strings.Builder
	addBits(&buf, 21, 6)             // message type
	addBits(&buf, 0, 2)              // repeat indicator
	addBits(&buf, uint64(mmsi), 30)  // MMSI
	addBits(&buf, 1, 5)              // aid type
	nameField := encodeName(name, 20)
	buf.WriteString(nameField)
	// оставшиеся поля добиваем нулями до полной длины
	addBits(&buf, 0, 1)              // position accuracy
	addBits(&buf, uint64(55123456), 28) // longitude
	addBits(&buf, uint64(20234567), 27) // latitude
	addBits(&buf, 0, 120)            // dimensions
	addBits(&buf, 0, 4)              // EPFD
	addBits(&buf, 0, 6)              // UTC second
	addBits(&buf, 0, 1)              // off-position indicator
	addBits(&buf, 0, 8)              // regional reserved
	addBits(&buf, 0, 1)              // RAIM flag
	addBits(&buf, 0, 1)              // virtual-aid flag
	addBits(&buf, 0, 1)              // assigned mode flag
	addBits(&buf, 0, 19)             // radio status
	return buf.String()
}

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "48333" // порт по умолчанию изменён на 48333
	}
	intervalMs, _ := strconv.Atoi(os.Getenv("INTERVAL_MS"))
	if intervalMs <= 0 {
		intervalMs = 3000
	}

	listener, err := net.Listen("tcp", ":"+port)
	if err != nil {
		log.Fatal("Listen error:", err)
	}
	defer listener.Close()
	log.Printf("AIS Generator listening on :%s (interval %d ms)", port, intervalMs)

	// Генерируем набор сообщений динамически
	mmsi := uint32(273117700)
	name := "MARINE"
	atonName := "SABETTA"

	messages := []string{
		buildAISMessage(type1Payload(mmsi)),
		buildAISMessage(type4Payload(mmsi)),
		buildAISMessage(type5Payload(mmsi, name)),
		buildAISMessage(type21Payload(mmsi, atonName)),
	}

	for {
		conn, err := listener.Accept()
		if err != nil {
			log.Println("Accept error:", err)
			continue
		}
		log.Println("Client connected:", conn.RemoteAddr())
		go handleClient(conn, messages, time.Duration(intervalMs)*time.Millisecond)
	}
}

func handleClient(conn net.Conn, messages []string, interval time.Duration) {
	defer conn.Close()
	writer := bufio.NewWriter(conn)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	i := 0
	for range ticker.C {
		msg := messages[i%len(messages)]
		writer.WriteString(msg)
		writer.Flush()
		log.Printf("Sent: %s", strings.TrimSpace(msg))
		i++
	}
}
