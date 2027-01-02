// Lumferry HarmonyOS NEXT native screen-capture bridge.
// AVScreenCapture (Surface mode) -> AVCodec H.264 encoder -> N-API callback -> ArkTS WebSocket.
// Each frame passed to ArkTS is already in Lumferry wire format:
//   byte0 flags (1=config, 2=key, 0=delta) + bytes1..4 PTS(ms) big-endian + Annex-B H.264.

#include <napi/native_api.h>
#include <hilog/log.h>

#include <multimedia/player_framework/native_avscreen_capture.h>
#include <multimedia/player_framework/native_avscreen_capture_base.h>
#include <multimedia/player_framework/native_avcodec_base.h>
#include <multimedia/player_framework/native_avcodec_videoencoder.h>
#include <multimedia/player_framework/native_averrors.h>
#include <native_window/external_window.h>

#include <atomic>
#include <cstdint>
#include <cstring>
#include <mutex>
#include <vector>

#define LUMFERRY_LOG_TAG "LumferryCapture"
#define LOGI(...) OH_LOG_Print(LOG_APP, LOG_INFO, 0x0000, LUMFERRY_LOG_TAG, __VA_ARGS__)
#define LOGE(...) OH_LOG_Print(LOG_APP, LOG_ERROR, 0x0000, LUMFERRY_LOG_TAG, __VA_ARGS__)

namespace {

struct FramePacket {
    uint8_t* data;
    size_t len;
};

std::mutex g_mutex;
napi_threadsafe_function g_tsfn = nullptr;
OH_AVScreenCapture* g_capture = nullptr;
OH_AVCodec* g_encoder = nullptr;
OHNativeWindow* g_surface = nullptr;
std::atomic<bool> g_running{false};
std::atomic<bool> g_configSent{false};
// 最近一次 SPS/PPS 配置帧（Annex-B）：电脑重连、刷新页面或请求重置视频时先重发配置再送 IDR。
std::mutex g_cfgMutex;
std::vector<uint8_t> g_configCache;

void StoreConfig(const uint8_t* data, size_t len) {
    if (data == nullptr || len == 0) {
        return;
    }
    std::lock_guard<std::mutex> lock(g_cfgMutex);
    g_configCache.assign(data, data + len);
}

void EmitFrame(uint8_t flags, int64_t ptsMs, const uint8_t* payload, size_t payloadLen) {
    if (payload == nullptr || payloadLen == 0 || !g_running.load()) {
        return;
    }
    napi_threadsafe_function tsfn = g_tsfn;
    if (tsfn == nullptr) {
        return;
    }
    size_t total = 5 + payloadLen;
    FramePacket* pkt = new FramePacket();
    pkt->data = new uint8_t[total];
    pkt->len = total;
    pkt->data[0] = flags;
    uint32_t pts = static_cast<uint32_t>(ptsMs & 0xFFFFFFFFLL);
    pkt->data[1] = static_cast<uint8_t>((pts >> 24) & 0xFF);
    pkt->data[2] = static_cast<uint8_t>((pts >> 16) & 0xFF);
    pkt->data[3] = static_cast<uint8_t>((pts >> 8) & 0xFF);
    pkt->data[4] = static_cast<uint8_t>(pts & 0xFF);
    memcpy(pkt->data + 5, payload, payloadLen);
    napi_status st = napi_call_threadsafe_function(tsfn, pkt, napi_tsfn_blocking);
    if (st != napi_ok) {
        delete[] pkt->data;
        delete pkt;
    }
}

void CallJs(napi_env env, napi_value jsCb, void* context, void* data) {
    FramePacket* pkt = static_cast<FramePacket*>(data);
    if (env != nullptr && jsCb != nullptr && pkt != nullptr) {
        napi_value ab;
        void* buf = nullptr;
        if (napi_create_arraybuffer(env, pkt->len, &buf, &ab) == napi_ok && buf != nullptr) {
            memcpy(buf, pkt->data, pkt->len);
            napi_value undefined;
            napi_get_undefined(env, &undefined);
            napi_call_function(env, undefined, jsCb, 1, &ab, nullptr);
        }
    }
    if (pkt != nullptr) {
        delete[] pkt->data;
        delete pkt;
    }
}

void OnEncoderError(OH_AVCodec* codec, int32_t errorCode, void* userData) {
    LOGE("encoder error %{public}d", errorCode);
}

void OnEncoderFormatChanged(OH_AVCodec* codec, OH_AVFormat* format, void* userData) {
    if (format == nullptr || !g_running.load()) {
        return;
    }
    uint8_t* addr = nullptr;
    size_t size = 0;
    bool ok = OH_AVFormat_GetBuffer(format, OH_MD_KEY_CODEC_CONFIG, &addr, &size);
    if (ok && addr != nullptr && size > 0) {
        StoreConfig(addr, size);
        g_configSent.store(true);
        EmitFrame(1, 0, addr, size);
    }
}

void OnNeedInputBuffer(OH_AVCodec* codec, uint32_t index, OH_AVBuffer* buffer, void* userData) {
    // Surface 模式：把输入 buffer 交还给编码器，由 AVScreenCapture 写入画面。
    OH_VideoEncoder_PushInputBuffer(codec, index);
}

void OnNewOutputBuffer(OH_AVCodec* codec, uint32_t index, OH_AVBuffer* buffer, void* userData) {
    if (buffer != nullptr && g_running.load()) {
        OH_AVCodecBufferAttr attr;
        memset(&attr, 0, sizeof(attr));
        if (OH_AVBuffer_GetBufferAttr(buffer, &attr) == AV_ERR_OK && attr.size > 0) {
            uint8_t* addr = OH_AVBuffer_GetAddr(buffer);
            if (addr != nullptr) {
                bool isCfg = (attr.flags & AVCODEC_BUFFER_FLAGS_CODEC_DATA) != 0;
                bool isKey = (attr.flags & AVCODEC_BUFFER_FLAGS_SYNC_FRAME) != 0;
                int64_t ptsMs = attr.pts / 1000;
                if (isCfg) {
                    StoreConfig(addr, static_cast<size_t>(attr.size));
                    if (!g_configSent.load()) {
                        g_configSent.store(true);
                        EmitFrame(1, 0, addr, static_cast<size_t>(attr.size));
                    }
                } else {
                    EmitFrame(isKey ? 2 : 0, ptsMs, addr, static_cast<size_t>(attr.size));
                }
            }
        }
    }
    OH_VideoEncoder_FreeOutputBuffer(codec, index);
}

void OnCaptureError(OH_AVScreenCapture* capture, int32_t errorCode, void* userData) {
    LOGE("screen capture error %{public}d", errorCode);
}

void OnCaptureState(OH_AVScreenCapture* capture, OH_AVScreenCaptureStateCode stateCode, void* userData) {
    LOGI("capture state %{public}d", static_cast<int>(stateCode));
    if (stateCode == OH_SCREEN_CAPTURE_STATE_STOPPED_BY_USER) {
        g_running.store(false);
    }
}

void StopInternal() {
    std::lock_guard<std::mutex> lock(g_mutex);
    bool wasRunning = g_running.exchange(false);
    if (g_capture != nullptr) {
        OH_AVScreenCapture_StopScreenCapture(g_capture);
        OH_AVScreenCapture_Release(g_capture);
        g_capture = nullptr;
    }
    if (g_encoder != nullptr) {
        OH_VideoEncoder_Stop(g_encoder);
        OH_VideoEncoder_Destroy(g_encoder);
        g_encoder = nullptr;
    }
    if (g_surface != nullptr) {
        OH_NativeWindow_DestroyNativeWindow(g_surface);
        g_surface = nullptr;
    }
    if (g_tsfn != nullptr) {
        napi_release_threadsafe_function(g_tsfn, napi_tsfn_release);
        g_tsfn = nullptr;
    }
    if (wasRunning) {
        LOGI("capture stopped");
    }
}

bool StartInternal(int32_t width, int32_t height, napi_threadsafe_function tsfn) {
    std::lock_guard<std::mutex> lock(g_mutex);
    g_tsfn = tsfn;
    g_configSent.store(false);
    {
        std::lock_guard<std::mutex> cfgLock(g_cfgMutex);
        g_configCache.clear();
    }

    g_encoder = OH_VideoEncoder_CreateByMime("video/avc");
    if (g_encoder == nullptr) {
        LOGE("OH_VideoEncoder_CreateByMime failed");
        return false;
    }
    OH_AVFormat* format = OH_AVFormat_Create();
    OH_AVFormat_SetIntValue(format, OH_MD_KEY_WIDTH, width);
    OH_AVFormat_SetIntValue(format, OH_MD_KEY_HEIGHT, height);
    OH_AVFormat_SetDoubleValue(format, OH_MD_KEY_FRAME_RATE, 30.0);
    OH_AVFormat_SetLongValue(format, OH_MD_KEY_BITRATE, 8000000);
    int32_t ret = OH_VideoEncoder_Configure(g_encoder, format);
    OH_AVFormat_Destroy(format);
    if (ret != AV_ERR_OK) {
        LOGE("OH_VideoEncoder_Configure failed %{public}d", ret);
        return false;
    }

    OH_AVCodecCallback cb;
    cb.onError = OnEncoderError;
    cb.onStreamChanged = OnEncoderFormatChanged;
    cb.onNeedInputBuffer = OnNeedInputBuffer;
    cb.onNewOutputBuffer = OnNewOutputBuffer;
    ret = OH_VideoEncoder_RegisterCallback(g_encoder, cb, nullptr);
    if (ret != AV_ERR_OK) {
        LOGE("OH_VideoEncoder_RegisterCallback failed %{public}d", ret);
        return false;
    }
    ret = OH_VideoEncoder_GetSurface(g_encoder, &g_surface);
    if (ret != AV_ERR_OK || g_surface == nullptr) {
        LOGE("OH_VideoEncoder_GetSurface failed %{public}d", ret);
        return false;
    }
    ret = OH_VideoEncoder_Prepare(g_encoder);
    if (ret != AV_ERR_OK) {
        LOGE("OH_VideoEncoder_Prepare failed %{public}d", ret);
        return false;
    }
    ret = OH_VideoEncoder_Start(g_encoder);
    if (ret != AV_ERR_OK) {
        LOGE("OH_VideoEncoder_Start failed %{public}d", ret);
        return false;
    }

    g_capture = OH_AVScreenCapture_Create();
    if (g_capture == nullptr) {
        LOGE("OH_AVScreenCapture_Create failed");
        return false;
    }
    OH_AVScreenCapture_SetErrorCallback(g_capture, OnCaptureError, nullptr);
    OH_AVScreenCapture_SetStateCallback(g_capture, OnCaptureState, nullptr);
    OH_AVScreenCapture_SetCanvasRotation(g_capture, true);

    OH_AVScreenCaptureConfig config;
    memset(&config, 0, sizeof(config));
    config.captureMode = OH_CAPTURE_HOME_SCREEN;
    config.dataType = OH_ORIGINAL_STREAM;
    config.videoInfo.videoCapInfo.videoFrameWidth = static_cast<int32_t>(width);
    config.videoInfo.videoCapInfo.videoFrameHeight = static_cast<int32_t>(height);
    config.videoInfo.videoCapInfo.videoSource = OH_VIDEO_SOURCE_SURFACE_RGBA;
    config.videoInfo.videoEncInfo.videoCodec = OH_H264;
    config.videoInfo.videoEncInfo.videoBitrate = 8000000;
    config.videoInfo.videoEncInfo.videoFrameRate = 30;

    ret = OH_AVScreenCapture_Init(g_capture, config);
    if (ret != AV_SCREEN_CAPTURE_ERR_OK) {
        LOGE("OH_AVScreenCapture_Init failed %{public}d", ret);
        return false;
    }
    g_running.store(true);
    ret = OH_AVScreenCapture_StartScreenCaptureWithSurface(g_capture, g_surface);
    if (ret != AV_SCREEN_CAPTURE_ERR_OK) {
        g_running.store(false);
        LOGE("StartScreenCaptureWithSurface failed %{public}d", ret);
        return false;
    }
    LOGI("capture started %{public}dx%{public}d", width, height);
    return true;
}

napi_value StartCapture(napi_env env, napi_callback_info info) {
    size_t argc = 3;
    napi_value argv[3] = {nullptr, nullptr, nullptr};
    napi_get_cb_info(env, info, &argc, argv, nullptr, nullptr);
    int32_t width = 720;
    int32_t height = 1280;
    if (argc >= 2) {
        napi_get_value_int32(env, argv[0], &width);
        napi_get_value_int32(env, argv[1], &height);
    }
    napi_value cb = argc >= 3 ? argv[2] : nullptr;
    napi_valuetype vt = napi_undefined;
    if (cb != nullptr) {
        napi_typeof(env, cb, &vt);
    }
    if (vt != napi_function) {
        napi_throw_error(env, nullptr, "startCapture requires callback function");
        return nullptr;
    }
    if (width <= 0 || height <= 0) {
        napi_throw_error(env, nullptr, "invalid capture size");
        return nullptr;
    }
    StopInternal();
    napi_threadsafe_function tsfn = nullptr;
    napi_value resourceName = nullptr;
    napi_create_string_utf8(env, "LumferryCapture", NAPI_AUTO_LENGTH, &resourceName);
    napi_status st = napi_create_threadsafe_function(env, cb, nullptr, resourceName, 0, 16,
                                                     nullptr, nullptr, nullptr, CallJs, &tsfn);
    if (st != napi_ok || tsfn == nullptr) {
        napi_throw_error(env, nullptr, "create threadsafe function failed");
        return nullptr;
    }
    if (!StartInternal(width, height, tsfn)) {
        napi_release_threadsafe_function(tsfn, napi_tsfn_release);
        StopInternal();
        napi_throw_error(env, nullptr, "start screen capture failed");
        return nullptr;
    }
    return nullptr;
}

napi_value StopCapture(napi_env env, napi_callback_info info) {
    StopInternal();
    return nullptr;
}

napi_value RequestKeyFrame(napi_env env, napi_callback_info info) {
    // 先重发缓存的 SPS/PPS 配置帧：电脑端新接入的页面（或刷新/重连）才能独立解码后续关键帧。
    std::vector<uint8_t> cfg;
    {
        std::lock_guard<std::mutex> cfgLock(g_cfgMutex);
        cfg = g_configCache;
    }
    if (!cfg.empty() && g_running.load()) {
        EmitFrame(1, 0, cfg.data(), cfg.size());
    }
    std::lock_guard<std::mutex> lock(g_mutex);
    if (g_encoder != nullptr && g_running.load()) {
        OH_AVFormat* fmt = OH_AVFormat_Create();
        if (fmt != nullptr) {
            OH_AVFormat_SetIntValue(fmt, OH_MD_KEY_REQUEST_I_FRAME, 1);
            OH_VideoEncoder_SetParameter(g_encoder, fmt);
            OH_AVFormat_Destroy(fmt);
        }
    }
    return nullptr;
}

napi_value Init(napi_env env, napi_value exports) {
    napi_property_descriptor desc[] = {
        {"startCapture", nullptr, StartCapture, nullptr, nullptr, nullptr, napi_default, nullptr},
        {"stopCapture", nullptr, StopCapture, nullptr, nullptr, nullptr, napi_default, nullptr},
        {"requestKeyFrame", nullptr, RequestKeyFrame, nullptr, nullptr, nullptr, napi_default, nullptr},
    };
    napi_define_properties(env, exports, sizeof(desc) / sizeof(desc[0]), desc);
    return exports;
}

} // namespace

EXTERN_C_START
static napi_value InitModule(napi_env env, napi_value exports) {
    return Init(env, exports);
}
EXTERN_C_END

static napi_module g_module = {
    .nm_version = 1,
    .nm_flags = 0,
    .nm_filename = nullptr,
    .nm_register_func = InitModule,
    .nm_modname = "lumferry_capture",
    .nm_priv = nullptr,
    .reserved = {0},
};

extern "C" __attribute__((constructor)) void RegisterLumferryCaptureModule() {
    napi_module_register(&g_module);
}