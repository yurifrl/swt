package transcribe

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os/exec"
)

const sampleRate = 16000

// Soundcore's Ogg Opus files can contain pages that independent remuxed
// fragments cannot decode. Decode the stream once and split on PCM samples.
// A pipe applies backpressure and leaves no plaintext audio on disk.
func decode(ctx context.Context, ogg []byte, emit func([]byte)) error {
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-f", "ogg", "-i", "pipe:0",
		"-map", "0:a:0", "-ac", "1", "-ar", fmt.Sprint(sampleRate), "-f", "s16le", "pipe:1")
	cmd.Env = []string{"LANG=C"}
	cmd.Stdin = bytes.NewReader(ogg)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	readErr := splitPCM(stdout, emit)
	stdout.Close()
	if err = cmd.Wait(); err != nil {
		return fmt.Errorf("decode Ogg: %w", err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return readErr
}

func splitPCM(src io.Reader, emit func([]byte)) error {
	const size = sampleRate * 2 * segmentSeconds
	total := 0
	var carry []byte
	for {
		// Reserve a standard PCM WAVE header so even the last short chunk is
		// a self-contained input for both the local server and OpenRouter.
		block := make([]byte, 44+size)
		offset := copy(block[44:], carry)
		n, err := io.ReadFull(src, block[44+offset:])
		n += offset
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return err
		}
		if n%2 != 0 {
			return errors.New("incomplete PCM sample")
		}
		if n == size {
			// Avoid splitting a spoken word when a nearby pause exists. Keep
			// every sample exactly once, including on a checkpointed retry.
			end := pauseBoundary(block[44:])
			carry = block[44+end:]
			n = end
		}
		if n != 0 {
			copy(block, "RIFF....WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00")
			binary.LittleEndian.PutUint32(block[4:], uint32(n+36))
			binary.LittleEndian.PutUint32(block[24:], sampleRate)
			binary.LittleEndian.PutUint32(block[28:], sampleRate*2)
			copy(block[32:], "\x02\x00\x10\x00data")
			binary.LittleEndian.PutUint32(block[40:], uint32(n))
			emit(block[: 44+n : 44+n])
			total += n
		}
		if err != nil {
			break
		}
	}
	if total == 0 {
		return errors.New("no audio samples")
	}
	return nil
}

// Look for a quieter 160 ms window in the last five seconds of a full part.
// Prefer the latest pause. Constant background noise alone is not a pause.
func pauseBoundary(pcm []byte) int {
	const window = 2 * sampleRate * 160 / 1000
	energy := func(start int) int64 {
		var sum int64
		for i := start; i < start+window; i += 2 {
			v := int64(int16(binary.LittleEndian.Uint16(pcm[i:])))
			sum += v * v
		}
		return sum
	}
	end := len(pcm)
	last := energy(end - window)
	if last < (window/2)*256*256 {
		return end
	}
	for i := end - 2*window; i >= end-5*sampleRate*2; i -= window / 2 {
		if energy(i) < last/16 {
			return i + window/2
		}
	}
	return end
}
