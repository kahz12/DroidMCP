package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kahz12/droidmcp/internal/core"
	"github.com/kahz12/droidmcp/internal/pathsec"
	"github.com/kahz12/droidmcp/internal/proc"
	"github.com/mark3labs/mcp-go/mcp"
)

// maxDim caps requested pixel dimensions so a caller cannot ask ffmpeg to
// allocate an absurd frame.
const maxDim = 100000

// Validation patterns for the free-form ffmpeg arguments. Because argv is
// passed to ffmpeg without a shell, the real risk is a value that ffmpeg itself
// would interpret as an extra option; these keep the tokens to safe shapes.
// (Paths never need this treatment: securePath returns an absolute path under
// root, which always begins with "/".)
var (
	reTimestamp = regexp.MustCompile(`^([0-9]+(\.[0-9]+)?|[0-9]{1,2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?)$`)
	reCodec     = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)
	reBitrate   = regexp.MustCompile(`^[0-9]+[kKmM]?$`)
)

// preflight validates a source/destination pair for the transform tools:
// both resolve safely under root, name different files, the source exists as a
// regular file, the destination holds no printf-style pattern and can be
// replaced, and the destination's parent directory is created. The returned dst
// is the file to replace: when the destination is a symlink, its target. On
// failure it returns a ready error result; on success errResult is nil.
func preflight(srcRel, dstRel string) (src, dst string, errResult *mcp.CallToolResult) {
	src, err := securePath(srcRel)
	if err != nil {
		return "", "", mcp.NewToolResultError(err.Error())
	}
	dst, err = securePath(dstRel)
	if err != nil {
		return "", "", mcp.NewToolResultError(err.Error())
	}
	// ffmpeg's image2 muxer expands printf-style patterns in the output name
	// ("IMG%d.jpg" writes IMG1.jpg), so a destination that is not the source
	// literally can still overwrite it — a file the same-file check below never
	// sees. No legitimate caller needs a pattern for a single output file.
	if strings.Contains(dstRel, "%") {
		return "", "", mcp.NewToolResultError("destination must not contain '%'")
	}
	info, err := os.Stat(src)
	if err != nil {
		return "", "", mcp.NewToolResultError(err.Error())
	}
	if info.IsDir() {
		return "", "", mcp.NewToolResultError("source is a directory")
	}
	// ffmpeg would block reading a FIFO until its timeout.
	if !info.Mode().IsRegular() {
		return "", "", mcp.NewToolResultError("source is not a regular file")
	}
	if dstInfo, statErr := os.Stat(dst); statErr == nil {
		// The destination must not be the source under another name (the same
		// path, a hard link, or a symlink under root pointing back at it):
		// converting a file onto itself would destroy the source.
		if os.SameFile(info, dstInfo) {
			return "", "", mcp.NewToolResultError("source and destination are the same file")
		}
		if !dstInfo.Mode().IsRegular() {
			return "", "", mcp.NewToolResultError("destination exists and is not a regular file")
		}
		// Publishing by rename only needs write access to the directory, so a
		// read-only destination must be refused explicitly, as an in-place write
		// would have.
		w, err := os.OpenFile(dst, os.O_WRONLY, 0)
		if err != nil {
			return "", "", mcp.NewToolResultError(err.Error())
		}
		_ = w.Close()
		// Rename replaces a symlink instead of writing through it; use the link's
		// target so the link keeps working (securePath already confined it).
		if real, err := pathsec.Resolve(dst); err == nil {
			dst = real
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", "", mcp.NewToolResultError(err.Error())
	}
	return src, dst, nil
}

func handleConvertImage(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	source, err := req.RequireString("source")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	destination, err := req.RequireString("destination")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	width := req.GetInt("width", 0)
	height := req.GetInt("height", 0)
	if err := validateDims(width, height); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	var outArgs []string
	if filter, ok := scaleFilter(width, height); ok {
		outArgs = append(outArgs, "-vf", filter)
	}
	// Quality only maps cleanly onto JPEG's -q:v; ignore it elsewhere so we do
	// not pass a flag the target encoder would reject.
	if q := req.GetInt("quality", 0); q > 0 && isJPEG(destination) {
		outArgs = append(outArgs, "-q:v", strconv.Itoa(qualityToQV(q)))
	}
	return runTransform(ctx, req, transform{
		tool: "convert_image", source: source, destination: destination, outArgs: outArgs,
	})
}

func handleThumbnail(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	source, err := req.RequireString("source")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	destination, err := req.RequireString("destination")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	width := req.GetInt("width", 0)
	height := req.GetInt("height", 0)
	if err := validateDims(width, height); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	// Default to a 320px-wide thumbnail (auto height) when no size is given.
	if width == 0 && height == 0 {
		width = 320
	}

	timestamp := req.GetString("timestamp", "0")
	if !reTimestamp.MatchString(timestamp) {
		return mcp.NewToolResultError("timestamp must be seconds (\"5\") or HH:MM:SS (\"00:00:05\")"), nil
	}

	outArgs := []string{"-frames:v", "1"}
	if filter, ok := scaleFilter(width, height); ok {
		outArgs = append(outArgs, "-vf", filter)
	}
	return runTransform(ctx, req, transform{
		tool: "thumbnail", source: source, destination: destination,
		// -ss before -i is input seeking (fast); harmless at 0 for still images.
		inArgs:  []string{"-ss", timestamp},
		outArgs: outArgs,
	})
}

func handleExtractAudio(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	source, err := req.RequireString("source")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	destination, err := req.RequireString("destination")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	codec := req.GetString("codec", "copy")
	if !reCodec.MatchString(codec) {
		return mcp.NewToolResultError("codec must be alphanumeric (e.g. \"copy\", \"mp3\", \"aac\")"), nil
	}
	bitrate := req.GetString("bitrate", "")
	if bitrate != "" && !reBitrate.MatchString(bitrate) {
		return mcp.NewToolResultError("bitrate must look like \"192k\" or \"320000\""), nil
	}

	outArgs := []string{"-vn", "-acodec", codec}
	if codec != "copy" && bitrate != "" {
		outArgs = append(outArgs, "-b:a", bitrate)
	}
	return runTransform(ctx, req, transform{
		tool: "extract_audio", source: source, destination: destination, outArgs: outArgs,
	})
}

// transform is one ffmpeg run from a source file to a destination file.
// inArgs and outArgs are the options placed before -i and before the output.
type transform struct {
	tool, source, destination string
	inArgs, outArgs           []string
}

// sourceFormats is ffmpeg's -format_whitelist for every source: the demuxers of
// self-contained image, audio and video files. Playlists and manifests (hls,
// concat, dash, imf, sdp, …) are left out because ffmpeg opens the files they
// name wherever those are, which would carry media from outside DROIDMCP_ROOT
// into it. The list has to be ffmpeg's own: it picks the demuxer by content, so
// a file extension proves nothing.
const sourceFormats = "" +
	// Images.
	"image2,image2pipe,apng,gif,ico,jpegxl_anim," +
	"bmp_pipe,dds_pipe,dpx_pipe,exr_pipe,gem_pipe,gif_pipe,hdr_pipe,j2k_pipe,jpeg_pipe," +
	"jpegls_pipe,jpegxl_pipe,pam_pipe,pbm_pipe,pcx_pipe,pfm_pipe,pgm_pipe,pgx_pipe,phm_pipe," +
	"photocd_pipe,png_pipe,ppm_pipe,psd_pipe,qdraw_pipe,qoi_pipe,sgi_pipe,sunrast_pipe,svg_pipe," +
	"tiff_pipe,webp_pipe,xbm_pipe,xpm_pipe,xwd_pipe," +
	// Containers that hold video, audio or both.
	"mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,flv,live_flv,asf,mpeg,mpegts,mpegvideo,ogg," +
	"rm,mxf,nut,nsv,wtv,ivf,swf,dv,dhav,gxf,yuv4mpegpipe," +
	// Raw video streams.
	"av1,obu,h261,h263,h264,hevc,vvc,evc,m4v,mjpeg,mjpeg_2000,vc1,vc1test,dirac,cavsvideo,avs2,avs3," +
	// Audio.
	"aac,ac3,ac4,eac3,aiff,amr,amrnb,amrwb,ape,au,caf,dsf,dts,dtshd,flac,gsm,iamf,loas,mlp,truehd," +
	"mp3,mpc,mpc8,oma,qcp,qoa,spdif,tak,tta,voc,w64,wav,wv,xwma"

// runTransform runs ffmpeg for t and publishes the result.
//
// ffmpeg writes into a temporary directory next to the destination, and the
// file is renamed over the destination only once it is complete. ffmpeg opens
// its output with truncation before it knows whether the conversion can work,
// so writing in place would turn any failure or timeout into the loss of the
// file that was already there.
func runTransform(ctx context.Context, req mcp.CallToolRequest, t transform) (*mcp.CallToolResult, error) {
	// Check the external tool before preflight so a missing ffmpeg leaves no
	// side effects (preflight creates the destination's parent directory).
	if err := ensureTool(ffmpegBin(), installFFmpegHint); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	src, dst, errRes := preflight(t.source, t.destination)
	if errRes != nil {
		return errRes, nil
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".droidmcp-media-*")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	// Same name as the destination: ffmpeg takes the output format from the
	// extension, and its messages mention the file.
	out := filepath.Join(tmp, filepath.Base(dst))

	args := append([]string{"-y"}, t.inArgs...)
	args = append(args, "-format_whitelist", sourceFormats, "-i", src)
	args = append(args, t.outArgs...)
	args = append(args, out)
	res := runTool(ctx, ffmpegBin(), args, toolTimeout(req))

	var failure string
	if res.Failed() {
		if strings.Contains(res.Stderr, "Format not on whitelist") {
			failure = "the source is not a supported image, audio or video file (playlists are refused: they can name files outside the root)"
		}
	} else if err := publish(tmp, out, dst); err != nil {
		failure = err.Error()
	}
	return renderMediaResult(res, t, failure)
}

// publish moves the finished output over dst, keeping the permissions of the
// file it replaces.
func publish(tmp, out, dst string) error {
	info, err := os.Stat(out)
	if err != nil || info.Size() == 0 {
		// ffmpeg also exits 0 when nothing was selected, such as a timestamp past
		// the end of the video.
		return errors.New("ffmpeg produced no output")
	}
	if entries, err := os.ReadDir(tmp); err != nil {
		return err
	} else if len(entries) > 1 {
		return errors.New("the destination format is written as several files, which is not supported")
	}
	if old, err := os.Stat(dst); err == nil && old.Mode().Perm() != info.Mode().Perm() {
		if err := os.Chmod(out, old.Mode().Perm()); err != nil {
			return err
		}
	}
	// Flush to disk before the rename makes the file visible: otherwise a crash
	// could leave an empty destination with the previous file already gone.
	f, err := os.Open(out)
	if err != nil {
		return err
	}
	err = f.Sync()
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(out, dst)
}

// validateDims rejects negative or oversized pixel dimensions.
func validateDims(width, height int) error {
	if width < 0 || height < 0 {
		return fmt.Errorf("width and height must be >= 0")
	}
	if width > maxDim || height > maxDim {
		return fmt.Errorf("width and height must be <= %d", maxDim)
	}
	return nil
}

// scaleFilter builds an ffmpeg "scale=w:h" filter. A zero dimension becomes -1
// (keep aspect ratio). When both are zero there is nothing to scale and ok is
// false.
func scaleFilter(width, height int) (string, bool) {
	if width <= 0 && height <= 0 {
		return "", false
	}
	w, h := -1, -1
	if width > 0 {
		w = width
	}
	if height > 0 {
		h = height
	}
	return fmt.Sprintf("scale=%d:%d", w, h), true
}

// isJPEG reports whether path has a JPEG extension (case-insensitive, matching
// classifyMedia's lowercased-extension convention).
func isJPEG(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return true
	default:
		return false
	}
}

// qualityToQV maps a user-facing quality (1-100, higher is better) onto
// ffmpeg's mjpeg -q:v scale (2 best .. 31 worst).
func qualityToQV(quality int) int {
	if quality < 1 {
		quality = 1
	}
	if quality > 100 {
		quality = 100
	}
	qv := 31 - int(math.Round(float64(quality-1)/99.0*29.0))
	if qv < 2 {
		qv = 2
	}
	if qv > 31 {
		qv = 31
	}
	return qv
}

// toolTimeout reads the optional timeout_seconds argument and clamps it to the
// allowed range. 0 lets runTool apply its default.
func toolTimeout(req mcp.CallToolRequest) time.Duration {
	return core.TimeoutArg(req, 0, maxToolTimeout)
}

// renderMediaResult turns a completed tool run into the JSON tool response.
// Non-zero exit / timeout / cancel are surfaced as error results with a tail of
// stderr (ffmpeg puts the useful diagnostics at the end), and so is a failure
// that the run itself does not show, explained in "error".
func renderMediaResult(res *proc.Result, t transform, failure string) (*mcp.CallToolResult, error) {
	ok := !res.Failed() && failure == ""
	out := map[string]any{
		"ok":          ok,
		"tool":        t.tool,
		"source":      t.source,
		"destination": t.destination,
		"exit_code":   res.ExitCode,
		"duration_ms": res.DurationMs,
	}
	if res.TimedOut {
		out["timed_out"] = true
	}
	if res.Cancelled {
		out["cancelled"] = true
	}
	if res.Truncated {
		out["truncated"] = true
	}
	if failure != "" {
		out["error"] = failure
	}
	if !ok {
		out["stderr"] = tailString(res.Stderr, 2000)
		body, _ := json.Marshal(out)
		return mcp.NewToolResultError(string(body)), nil
	}
	body, _ := json.Marshal(out)
	return mcp.NewToolResultText(string(body)), nil
}

// tailString returns the last n characters of s (rune-safe), so an error
// message keeps the most relevant final lines without ballooning the response.
func tailString(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "..." + string(r[len(r)-n:])
}
