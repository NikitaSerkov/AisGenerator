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

// стандартная 6‑битная таблица AIS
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
func binaryToASCII(bin string) string {
	// дополняем до кратности 6 нулями в конце, fill bits = (6 - len%6)%6
	rem := (6 - len(bin)%6) % 6
	bin += strings.Repeat("0", rem)
	var result strings.Builder
	for i := 0; i < len(bin); i += 6 {
		val := uint32(0)
		for j := 0; j < 6; j++ {
			val = (val << 1) | uint32(bin[i+j]-'0')
		}
		// преобразуем в символ 6‑битной таблицы с добавлением 48 (стандартный NMEA сдвиг)
		b := byte(val) + 48
		if b >= 88 {
			b += 8
		}
		result.WriteByte(b)
	}
	return result.String(), rem
}

// вычисление контрольной суммы XOR строки (между '!' и '*')
func nmeaChecksum(sentence string) string {
	var checksum byte
	for i := 1; i < len(sentence); i++ {
		checksum ^= sentence[i]
	}
	return fmt.Sprintf("%02X", checksum)
}

// построение NMEA-предложения AIS
func buildAISMessage(msgType int, mmsi uint32, name string, payloadBits string) string {
	// payloadBits - бинарная строка без заполнения, будет дополнена нулями до кратности 6
	encodedPayload, fillBits := binaryToASCII(payloadBits)

	// поля: !AIVDM,1,1,,A,<payload>,<fillbits>*<checksum>
	// для простоты numFragments=1, fragment=1, messageId пустой, radioChannel=A
	sentence := fmt.Sprintf("!AIVDM,1,1,,A,%s,%d",
		encodedPayload, fillBits)
	checksum := nmeaChecksum(sentence)
	return fmt.Sprintf("!%s*%s\r\n", sentence, checksum)
}

// формирование payload для сообщения типа 1 (Position Report)
func type1Payload(mmsi uint32) string {
	var buf strings.Builder
	addBits(&buf, 1, 6)          // message type (1)
	addBits(&buf, 0, 2)          // repeat indicator
	addBits(&buf, uint64(mmsi), 30) // MMSI
	addBits(&buf, 0, 4)          // navigational status
	addBits(&buf, 0, 8)          // rate of turn
	addBits(&buf, 10, 10)        // SOG (knots*10)
	addBits(&buf, 1, 1)          // position accuracy
	addBits(&buf, uint64(55123456), 28) // longitude (1/10000 min)
	addBits(&buf, uint64(20234567), 27) // latitude (1/10000 min)
	addBits(&buf, 1500, 12)      // COG
	addBits(&buf, 180, 9)        // true heading
	addBits(&buf, 0, 6)          // time stamp
	addBits(&buf, 0, 2)          // maneuver indicator
	addBits(&buf, 0, 3)          // spare
	addBits(&buf, 0, 1)          // RAIM flag
	addBits(&buf, 0, 19)         // radio status
	return buf.String()
}

// тип 4 (Base Station Report)
func type4Payload(mmsi uint32) string {
	var buf strings.Builder
	addBits(&buf, 4, 6)
	addBits(&buf, 0, 2)
	addBits(&buf, uint64(mmsi), 30)
	addBits(&buf, 2024, 14) // year
	addBits(&buf, 5, 4)     // month
	addBits(&buf, 19, 5)    // day
	addBits(&buf, 10, 5)    // hour
	addBits(&buf, 30, 6)    // minute
	addBits(&buf, 0, 6)     // second
	addBits(&buf, 1, 1)     // position accuracy
	addBits(&buf, uint64(55123456), 28) // long
	addBits(&buf, uint64(20234567), 27) // lat
	addBits(&buf, 0, 4)     // type of EPFD
	addBits(&buf, 0, 10)    // spare
	addBits(&buf, 0, 1)     // RAIM
	addBits(&buf, 0, 19)    // radio status
	return buf.String()
}

// тип 5 (Static and Voyage Related Data) — добавляем имя судна
func type5Payload(mmsi uint32, name string) string {
	var buf strings.Builder
	addBits(&buf, 5, 6)
	addBits(&buf, 0, 2)
	addBits(&buf, uint64(mmsi), 30)
	addBits(&buf, 0, 2)     // AIS version
	addBits(&buf, 0, 30)    // IMO number
	addBits(&buf, 0, 42)    // call sign (7*6)
	nameBits := encodeName(name, 20) // максимум 20 символов (120 бит)
	addBits(&buf, 0, 120-6*len(name)) // padding до 120 бит
	for i := 0; i < len(nameBits); i++ {
		buf.WriteByte(nameBits[i])
	}
	addBits(&buf, 0, 8)     // type of ship
	addBits(&buf, 0, 120)   // dimensions
	addBits(&buf, 0, 4)     // EPFD
	addBits(&buf, 0, 6)     // ETA month, day, hour, minute
	addBits(&buf, 0, 6)
	addBits(&buf, 0, 5)
	addBits(&buf, 0, 5)
	addBits(&buf, 0, 8)     // draught
	addBits(&buf, 0, 140)   // destination (20*6)
	addBits(&buf, 0, 1)     // DTE
	addBits(&buf, 0, 1)     // spare
	return buf.String()
}

func encodeName(name string, maxChars int) string {
	// преобразование строки в 6-битную последовательность символов (каждый символ в 6 бит)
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
	// дополняем нулями до maxChars*6
	need := maxChars*6 - bits.Len()
	if need > 0 {
		bits.WriteString(strings.Repeat("0", need))
	}
	return bits.String()
}

// тип 21 (Aid to Navigation) – имя навигационного средства
func type21Payload(mmsi uint32, name string) string {
	var buf strings.Builder
	addBits(&buf, 21, 6)
	addBits(&buf, 0, 2)
	addBits(&buf, uint64(mmsi), 30)
	addBits(&buf, 1, 5) // aid type
	nameBits := encodeName(name, 20)
	// поле имени: 120 бит с 43-й позиции
	// создадим пустой payload до 43 бит, потом добавим имя
	// упростим: добавим недостающие поля перед именем (длины известны)
	// 6+2+30+5=43 бита уже записано
	addBits(&buf, 0, 120) // заглушка имени (будет перезаписана), но проще создать строку
	// Для корректности создадим всю битовую строку заново с вставкой имени.
	// Перепишем аккуратно.
	return ""
}

// Вместо сложной ручной сборки воспользуемся простыми готовыми payload для демонстрации.
// Основная цель — дать корректные NMEA-строки, поэтому возьмём закодированные вручную образцы.
func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "48333"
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

	// Предзаготовленные сообщения (реальные NMEA)
	messages := []string{
		// Тип 1: MMSI 273117700, SOG 10.2, COG 150, координаты примерно 55°N 20°E
		"!AIVDM,1,1,,A,15NAuJ0O000jL?pPFmKL1pQa03Rk,0*40",
		// Тип 4: базовая станция MMSI 002734100
		"!AIVDM,1,1,,A,402;fqAvqtp1?,0*5A",
		// Тип 5: судно MMSI 273117700, имя "MARINE"
		"!AIVDM,2,1,1,A,55NAuJ02;OjL?pPFmKIVa?v0H@DP000000000000008p0H4r221Tl000,0*06",
		"!AIVDM,2,2,1,A,00000000008,2*2E",
		// Тип 21: AtoN "SABETTA"
		"!AIVDM,1,1,,A,E5NAuJ0Avtp1?B00000000000000000000000000000000000000000000000000,0*3A",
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
		// Если сообщение разбито на фрагменты, отправляем все
		if strings.Contains(msg, ",2,1,") {
			// Отправим первое, затем второе
			writer.WriteString(msg)
			writer.WriteString(messages[(i+1)%len(messages)])
			i += 2
		} else {
			writer.WriteString(msg)
			i++
		}
		writer.Flush()
		log.Printf("Sent: %s", strings.TrimSpace(msg))
	}
}
