// blewatch.cs — LinkBeam 的 Windows 低功耗蓝牙（BLE）广播监听小工具。
//
// 为什么需要它：Windows 上监听 BLE 广播的唯一稳定接口是 WinRT 的
// Windows.Devices.Bluetooth.Advertisement.BluetoothLEAdvertisementWatcher。
// Go 标准库没有 WinRT 绑定，PowerShell 5.1 又无法把 WinRT 事件回调派发回
// 脚本块（实测收到 0 个事件），所以用一个很小的 .NET Framework 控制台程序
// 调用 WinRT，由 LinkBeam 主程序在“扫描蓝牙”时拉起、读它的标准输出。
//
// 用法： blewatch.exe [秒数]       （2..30，默认 7）
// 输出： 每行一个 JSON 对象，字段：
//   addr        BLE 地址（12 位大写十六进制，不含冒号）
//   name        广播里的 LocalName（没有则为空串）
//   rssi        最强信号强度 dBm
//   connectable 是否可连接广播
//   count       收到该设备广播的次数
//   uuids       广播里出现的 16 位服务 UUID（已展开成标准 128 位写法，逗号分隔）
//   mfg         厂商 Company ID（十进制，逗号分隔）
//   mfgHex      厂商数据摘要 "companyId(4位hex):data(hex)"（去重，最多 3 条，逗号分隔）
//   出错时输出一行 {"error":"..."} 并以退出码 2 结束。
//
// 编译（不需要装 SDK，Windows 自带的 .NET Framework 4.8 csc 即可）：
//   csc /nologo /target:exe /out:blewatch.exe /r:Windows.winmd
//       /r:System.Runtime.WindowsRuntime.dll
//       /r:System.Runtime.InteropServices.WindowsRuntime.dll
//       /r:System.Runtime.dll blewatch.cs
// 其中 Windows.winmd 可用 Windows SDK 的 UnionMetadata\Windows.winmd，
// 或任意包含 Windows.Devices.Bluetooth.Advertisement 的 winmd（详见 build.ps1）。
// 运行时只依赖系统自带的 .NET Framework 4.x 与 WinRT，不依赖任何第三方库。

using System;
using System.Collections.Concurrent;
using System.Collections.Generic;
using System.Globalization;
using System.Linq;
using System.Text;
using System.Threading;
using Windows.Devices.Bluetooth;
using Windows.Devices.Bluetooth.Advertisement;

static class Program
{
    sealed class Rec
    {
        public string Name = "";
        public short Rssi = -127;
        public bool Connectable;
        public long Count;
        public readonly HashSet<string> Uuids = new HashSet<string>();
        public readonly HashSet<int> MfgIds = new HashSet<int>();
        public readonly HashSet<string> MfgHex = new HashSet<string>();
    }

    static string Hex(byte[] b)
    {
        var sb = new StringBuilder(b.Length * 2);
        for (int i = 0; i < b.Length; i++) sb.Append(b[i].ToString("x2", CultureInfo.InvariantCulture));
        return sb.ToString();
    }

    static string Esc(string s)
    {
        var sb = new StringBuilder();
        foreach (char c in s)
        {
            if (c == '"' || c == '\\') { sb.Append('\\'); sb.Append(c); }
            else if (c < 0x20) { sb.Append(' '); }
            else sb.Append(c);
        }
        return sb.ToString();
    }

    static int Main(string[] args)
    {
        int secs = 7;
        if (args.Length > 0) int.TryParse(args[0], NumberStyles.Integer, CultureInfo.InvariantCulture, out secs);
        if (secs < 2) secs = 2;
        if (secs > 30) secs = 30;

        var map = new ConcurrentDictionary<ulong, Rec>();
        var stoppedError = "";
        var watcher = new BluetoothLEAdvertisementWatcher();
        watcher.ScanningMode = BluetoothLEScanningMode.Active;

        watcher.Received += delegate(BluetoothLEAdvertisementWatcher sender, BluetoothLEAdvertisementReceivedEventArgs e)
        {
            Rec r = map.GetOrAdd(e.BluetoothAddress, delegate(ulong a) { return new Rec(); });
            Interlocked.Increment(ref r.Count);
            if (e.RawSignalStrengthInDBm > r.Rssi) r.Rssi = e.RawSignalStrengthInDBm;
            if (e.AdvertisementType == BluetoothLEAdvertisementType.ConnectableDirected ||
                e.AdvertisementType == BluetoothLEAdvertisementType.ConnectableUndirected) r.Connectable = true;
            var ad = e.Advertisement;
            if (ad == null) return;
            if (!string.IsNullOrEmpty(ad.LocalName)) r.Name = ad.LocalName;
            if (ad.ServiceUuids != null)
            {
                foreach (var u in ad.ServiceUuids)
                {
                    lock (r.Uuids) { if (r.Uuids.Count < 12) r.Uuids.Add(u.ToString()); }
                }
            }
            if (ad.ManufacturerData != null)
            {
                foreach (var m in ad.ManufacturerData)
                {
                    lock (r.MfgIds) { if (r.MfgIds.Count < 8) r.MfgIds.Add((int)m.CompanyId); }
                    var data = m.Data;
                    if (data != null && data.Length > 0)
                    {
                        var bytes = new byte[data.Length];
                        Windows.Storage.Streams.DataReader.FromBuffer(data).ReadBytes(bytes);
                        string item = m.CompanyId.ToString("x4", CultureInfo.InvariantCulture) + ":" + Hex(bytes);
                        lock (r.MfgHex) { if (r.MfgHex.Count < 4) r.MfgHex.Add(item); }
                    }
                }
            }
        };
        watcher.Stopped += delegate(BluetoothLEAdvertisementWatcher sender, BluetoothLEAdvertisementWatcherStoppedEventArgs e)
        {
            if (e.Error != BluetoothError.Success) stoppedError = e.Error.ToString();
        };

        try { watcher.Start(); }
        catch (Exception ex)
        {
            Console.WriteLine("{\"error\":\"" + Esc(ex.Message) + "\"}");
            return 2;
        }
        Thread.Sleep(secs * 1000);
        try { watcher.Stop(); } catch { }

        if (stoppedError != "" && map.IsEmpty)
        {
            Console.WriteLine("{\"error\":\"BLE 监听被系统中止: " + Esc(stoppedError) + "\"}");
            return 2;
        }

        var sb = new StringBuilder();
        foreach (var kv in map.OrderByDescending(delegate(KeyValuePair<ulong, Rec> p) { return p.Value.Count; }))
        {
            Rec r = kv.Value;
            string addr = kv.Key.ToString("X12", CultureInfo.InvariantCulture);
            string uuids, mfgids, mfghex;
            lock (r.Uuids) { uuids = string.Join(",", r.Uuids.ToArray()); }
            lock (r.MfgIds) { mfgids = string.Join(",", r.MfgIds.Select(delegate(int x) { return x.ToString(CultureInfo.InvariantCulture); }).ToArray()); }
            lock (r.MfgHex) { mfghex = string.Join(",", r.MfgHex.ToArray()); }
            sb.Append("{\"addr\":\"" + addr + "\",\"name\":\"" + Esc(r.Name) + "\",\"rssi\":" + r.Rssi.ToString(CultureInfo.InvariantCulture) +
                ",\"connectable\":" + (r.Connectable ? "true" : "false") + ",\"count\":" + r.Count.ToString(CultureInfo.InvariantCulture) +
                ",\"uuids\":\"" + Esc(uuids) + "\",\"mfg\":\"" + Esc(mfgids) + "\",\"mfgHex\":\"" + Esc(mfghex) + "\"}");
            sb.Append("\n");
        }
        Console.OutputEncoding = new UTF8Encoding(false);
        Console.Write(sb.ToString());
        return 0;
    }
}