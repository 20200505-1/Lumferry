// blebeacon.cs — 光埠快传（Lumferry）Windows 低功耗蓝牙（BLE）匿名信标。
//
// 作用：电脑端打开附近发现后，用 WinRT BluetoothLEAdvertisementPublisher 持续广播
// 一个随机轮换的匿名标签（每 10 分钟换一次），手机端光埠快传 App 在蓝牙扫描里
// 看到同一个标签，就能确认“附近有安装了光埠快传的设备”。
//
// 广播内容只有：厂商数据 FFFF:4C 46 01 <8 字节标签>（FFFF 为测试用 Company ID，
// 4C 46 是光埠快传的 "LF" 魔数），不包含设备名、型号、MAC 地址或任何硬件/账号标识。
// 传统 BLE 广播包只有 31 字节，所以不再额外放 128 位服务 UUID，手机端按厂商数据前缀过滤。
//
// 用法： blebeacon.exe <16位十六进制标签>   （不传则用全 0 测试标签）
// 输出： 启动成功打印一行 {"ok":true}，之后持续广播直到进程被结束；
//        失败打印 {"error":"..."} 并以退出码 2 结束。
//
// 编译（与 blewatch.cs 相同，无需安装 SDK，Windows 自带 .NET Framework 4.8 csc）：
//   csc /nologo /target:exe /out:blebeacon.exe /r:Windows.winmd
//       /r:System.Runtime.WindowsRuntime.dll
//       /r:System.Runtime.InteropServices.WindowsRuntime.dll
//       /r:System.Runtime.dll blebeacon.cs

using System;
using System.Globalization;
using System.Text;
using System.Threading;
using Windows.Devices.Bluetooth;
using Windows.Devices.Bluetooth.Advertisement;
using Windows.Storage.Streams;

static class Program
{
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

    static byte[] ParseTag(string hex)
    {
        hex = (hex ?? "").Trim();
        if (hex.Length != 16) return null;
        var bytes = new byte[8];
        for (int i = 0; i < 8; i++)
        {
            byte v;
            if (!byte.TryParse(hex.Substring(i * 2, 2), NumberStyles.HexNumber, CultureInfo.InvariantCulture, out v)) return null;
            bytes[i] = v;
        }
        return bytes;
    }

    static int Main(string[] args)
    {
        Console.OutputEncoding = new UTF8Encoding(false);
        var tag = ParseTag(args.Length > 0 ? args[0] : "0000000000000000");
        if (tag == null)
        {
            Console.WriteLine("{\"error\":\"BLE 标签格式无效\"}");
            return 2;
        }
        var publisher = new BluetoothLEAdvertisementPublisher();
        var adv = publisher.Advertisement;
        // 厂商数据：0x4C 0x46 ("LF")、协议版本 0x01、8 字节匿名标签。
        var payload = new byte[11];
        payload[0] = 0x4C;
        payload[1] = 0x46;
        payload[2] = 0x01;
        Array.Copy(tag, 0, payload, 3, 8);
        var writer = new DataWriter();
        writer.WriteBytes(payload);
        IBuffer buf = writer.DetachBuffer();
        var mfg = new BluetoothLEManufacturerData(0xFFFF, buf);
        adv.ManufacturerData.Add(mfg);

        string stoppedError = "";
        publisher.StatusChanged += delegate(BluetoothLEAdvertisementPublisher sender, BluetoothLEAdvertisementPublisherStatusChangedEventArgs e)
        {
            if (e.Error != BluetoothError.Success) stoppedError = e.Error.ToString();
        };
        try
        {
            publisher.Start();
        }
        catch (Exception ex)
        {
            Console.WriteLine("{\"error\":\"" + Esc(ex.Message) + "\"}");
            return 2;
        }
        Thread.Sleep(500);
        Console.WriteLine("{\"ok\":true,\"status\":\"" + Esc(publisher.Status.ToString()) + "\"}");
        // 一直保持广播，直到父进程关闭本进程（或蓝牙被系统关闭）。
        for (int i = 0; i < 3600 * 24; i++)
        {
            Thread.Sleep(1000);
            if (stoppedError != "")
            {
                Console.WriteLine("{\"error\":\"BLE 广播被系统中止: " + Esc(stoppedError) + "\"}");
                try { publisher.Stop(); } catch { }
                return 2;
            }
        }
        try { publisher.Stop(); } catch { }
        return 0;
    }
}
