cmake_minimum_required(VERSION 3.5.0)
project(lumferry_capture)

set(NATIVERENDER_ROOT_PATH ${CMAKE_CURRENT_SOURCE_DIR})

add_library(lumferry_capture SHARED napi_init.cpp)

target_include_directories(lumferry_capture PRIVATE ${NATIVERENDER_ROOT_PATH})

target_link_libraries(lumferry_capture PUBLIC
    libace_napi.z.so
    libhilog_ndk.z.so
    libnative_media_core.so
    libnative_media_codecbase.so
    libnative_media_venc.so
    libnative_avscreen_capture.so
    libnative_window.so)