// SPDX-License-Identifier: GPL-3.0-only
//
// LumferryCast.cs — 光埠快传自研 Miracast 无线投屏接收器（WinForms + UWP XAML Islands）。
//
// 不启动 Windows 自带的「无线显示」Receiver.exe：进程内通过 XAML Islands 初始化
// CoreApplicationView，再使用系统级 Windows.Media.Miracast API 直接监听无线显示连接、
// 接收并渲染 Miracast MediaSource；同时通过 StreamControl 向发送端建议更高分辨率/码率。
//
// 编译：pwsh -File scripts/build-cast.ps1（产出 go/LumferryCast.exe）。

using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Globalization;
using System.IO;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading;
using System.Threading.Tasks;
using System.Windows.Forms;
using Windows.ApplicationModel.Core;
using Windows.Graphics;
using Windows.Media.Core;
using Windows.Media.Miracast;
using Windows.UI.Xaml.Hosting;

[ComImport, Guid("3cbcf1bf-2f76-4e9c-96ab-e84b37972554"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
public interface IDesktopWindowXamlSourceNative
{
    void AttachToWindow(IntPtr parentWnd);
    IntPtr get_WindowHandle();
}

internal sealed class QualityPreset
{
    public string Key;
    public string ShortLabel;
    public string FullLabel;
    public int Width;
    public int Height;
    public int BitrateMbps;

    public QualityPreset(string key, string shortLabel, string fullLabel, int width, int height, int bitrate)
    {
        Key = key;
        ShortLabel = shortLabel;
        FullLabel = fullLabel;
        Width = width;
        Height = height;
        BitrateMbps = bitrate;
    }

    public override string ToString()
    {
        return FullLabel;
    }
}

internal static class CastPaths
{
    public static readonly string AppData = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
    public static readonly string RunDir = Path.Combine(Path.Combine(AppData, "Lumferry"), "run");
    public static readonly string StateFile = Path.Combine(RunDir, "cast_state.json");
    public static readonly string PrefsFile = Path.Combine(RunDir, "cast_prefs.txt");
    public static readonly string HdcAddrFile = Path.Combine(RunDir, "cast_hdc.txt");
    public static readonly string ActionFile = Path.Combine(RunDir, "cast_action.txt");
}

internal static class NativeMethods
{
    public const int SW_HIDE = 0;
    public const int SW_SHOW = 5;
    public const int SW_RESTORE = 9;
    public const uint SWP_NOZORDER = 0x0004;
    public const uint SWP_NOACTIVATE = 0x0010;

    [DllImport("user32.dll")]
    public static extern bool SetProcessDPIAware();

    [DllImport("user32.dll")]
    public static extern bool SetWindowPos(IntPtr hWnd, IntPtr after, int x, int y, int cx, int cy, uint flags);

    [DllImport("user32.dll")]
    public static extern bool ShowWindow(IntPtr hWnd, int cmd);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern IntPtr FindWindow(string className, string windowName);

    [DllImport("user32.dll")]
    public static extern bool SetForegroundWindow(IntPtr hWnd);

    [DllImport("user32.dll")]
    public static extern bool IsWindowVisible(IntPtr hWnd);

    public const uint WM_DROPFILES = 0x0233;

    public delegate IntPtr SubclassProc(IntPtr hWnd, uint uMsg, IntPtr wParam, IntPtr lParam, UIntPtr uIdSubclass, IntPtr dwRefData);

    [DllImport("comctl32.dll")]
    public static extern bool SetWindowSubclass(IntPtr hWnd, SubclassProc pfnSubclass, UIntPtr uIdSubclass, IntPtr dwRefData);

    [DllImport("comctl32.dll")]
    public static extern bool RemoveWindowSubclass(IntPtr hWnd, SubclassProc pfnSubclass, UIntPtr uIdSubclass);

    [DllImport("comctl32.dll")]
    public static extern IntPtr DefSubclassProc(IntPtr hWnd, uint uMsg, IntPtr wParam, IntPtr lParam);

    [DllImport("shell32.dll", CharSet = CharSet.Unicode)]
    public static extern void DragAcceptFiles(IntPtr hWnd, bool fAccept);

    [DllImport("shell32.dll", EntryPoint = "DragQueryFileW", CharSet = CharSet.Unicode)]
    public static extern uint DragQueryFile(IntPtr hDrop, uint iFile, StringBuilder lpszFile, uint cch);

    [DllImport("shell32.dll")]
    public static extern void DragFinish(IntPtr hDrop);
}

internal sealed class QualityPicker : Control
{
    private readonly QualityPreset[] _presets;
    private readonly float _ui;
    private int _index;
    private bool _hover;
    private ContextMenuStrip _menu;

    public event EventHandler SelectedChanged;

    public QualityPreset Selected
    {
        get
        {
            if (_index < 0 || _index >= _presets.Length) return _presets[0];
            return _presets[_index];
        }
    }

    public QualityPicker(QualityPreset[] presets, int index, float ui)
    {
        _presets = presets;
        _ui = Math.Max(1f, ui);
        _index = Math.Max(0, Math.Min(presets.Length - 1, index));
        SetStyle(ControlStyles.UserPaint | ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer | ControlStyles.ResizeRedraw | ControlStyles.Selectable, true);
        TabStop = true;
        Cursor = Cursors.Hand;
        BuildMenu();
    }

    private void BuildMenu()
    {
        _menu = new ContextMenuStrip();
        _menu.ShowImageMargin = false;
        _menu.ShowCheckMargin = true;
        _menu.Font = new Font("Microsoft YaHei UI", 9.5F);
        _menu.BackColor = Color.White;
        _menu.ForeColor = Color.FromArgb(26, 44, 68);
        _menu.Padding = new Padding(4, 4, 4, 4);
        _menu.Renderer = new ToolStripProfessionalRenderer(new LightMenuColors());
        for (int i = 0; i < _presets.Length; i++)
        {
            ToolStripMenuItem item = new ToolStripMenuItem(_presets[i].FullLabel);
            item.Tag = i;
            item.ForeColor = Color.FromArgb(26, 44, 68);
            item.Padding = new Padding(0, 4, 8, 4);
            item.Click += delegate(object s, EventArgs e)
            {
                ToolStripMenuItem mi = s as ToolStripMenuItem;
                if (mi == null) return;
                int idx = (int)mi.Tag;
                if (idx == _index) return;
                _index = idx;
                Invalidate();
                EventHandler h = SelectedChanged;
                if (h != null) h(this, EventArgs.Empty);
            };
            _menu.Items.Add(item);
        }
    }

    private int S(int v) { return (int)Math.Round(v * _ui); }

    private void OpenMenu()
    {
        for (int i = 0; i < _menu.Items.Count; i++)
        {
            ToolStripMenuItem it = _menu.Items[i] as ToolStripMenuItem;
            if (it != null) it.Checked = (i == _index);
        }
        _menu.MinimumSize = new Size(Math.Max(Width, S(236)), 0);
        _menu.Show(this, new Point(0, Height + S(4)));
    }

    protected override void OnMouseDown(MouseEventArgs e)
    {
        base.OnMouseDown(e);
        if (e.Button == MouseButtons.Left)
        {
            Focus();
            OpenMenu();
        }
    }

    protected override void OnKeyDown(KeyEventArgs e)
    {
        base.OnKeyDown(e);
        if (e.KeyCode == Keys.Space || e.KeyCode == Keys.Enter || e.KeyCode == Keys.Down)
        {
            e.Handled = true;
            OpenMenu();
        }
    }

    protected override void OnMouseEnter(EventArgs e) { _hover = true; Invalidate(); base.OnMouseEnter(e); }
    protected override void OnMouseLeave(EventArgs e) { _hover = false; Invalidate(); base.OnMouseLeave(e); }
    protected override void OnGotFocus(EventArgs e) { Invalidate(); base.OnGotFocus(e); }
    protected override void OnLostFocus(EventArgs e) { Invalidate(); base.OnLostFocus(e); }

    protected override void OnPaint(PaintEventArgs e)
    {
        Graphics g = e.Graphics;
        g.SmoothingMode = SmoothingMode.AntiAlias;
        RectangleF r = new RectangleF(0.5f, 0.5f, Width - 1f, Height - 1f);
        using (GraphicsPath path = Theme.RoundRect(r, S(11)))
        using (SolidBrush b = new SolidBrush(_hover ? Color.FromArgb(246, 251, 255) : Color.White))
            g.FillPath(b, path);
        Color border = (Focused || _hover) ? Color.FromArgb(150, 196, 238) : Color.FromArgb(211, 229, 247);
        using (GraphicsPath path = Theme.RoundRect(r, S(11)))
        using (Pen p = new Pen(border, Math.Max(1f, _ui)))
            g.DrawPath(p, path);

        QualityPreset q = Selected;
        Rectangle textRect = new Rectangle(S(12), 0, Math.Max(10, Width - S(40)), Height);
        TextRenderer.DrawText(g, q.FullLabel, Font, textRect, Color.FromArgb(26, 44, 68), TextFormatFlags.VerticalCenter | TextFormatFlags.Left | TextFormatFlags.EndEllipsis | TextFormatFlags.NoPadding);

        float cx = Width - S(18), cy = Height / 2f;
        using (Pen pen = new Pen(Color.FromArgb(96, 122, 152), Math.Max(1.6f, 1.8f * _ui)))
        {
            pen.StartCap = LineCap.Round;
            pen.EndCap = LineCap.Round;
            pen.LineJoin = LineJoin.Round;
            g.DrawLines(pen, new PointF[]
            {
                new PointF(cx - 5f * _ui, cy - 2.5f * _ui),
                new PointF(cx, cy + 2.5f * _ui),
                new PointF(cx + 5f * _ui, cy - 2.5f * _ui)
            });
        }
    }

    private sealed class LightMenuColors : ProfessionalColorTable
    {
        public override Color MenuBorder { get { return Color.FromArgb(212, 229, 247); } }
        public override Color MenuItemBorder { get { return Color.FromArgb(196, 224, 248); } }
        public override Color MenuItemSelected { get { return Color.FromArgb(230, 244, 255); } }
        public override Color MenuItemSelectedGradientBegin { get { return Color.FromArgb(230, 244, 255); } }
        public override Color MenuItemSelectedGradientEnd { get { return Color.FromArgb(230, 244, 255); } }
        public override Color ToolStripDropDownBackground { get { return Color.White; } }
        public override Color ImageMarginGradientBegin { get { return Color.White; } }
        public override Color ImageMarginGradientMiddle { get { return Color.White; } }
        public override Color ImageMarginGradientEnd { get { return Color.White; } }
        public override Color CheckBackground { get { return Color.FromArgb(224, 242, 255); } }
        public override Color CheckSelectedBackground { get { return Color.FromArgb(214, 238, 255); } }
    }
}

internal sealed class PillView : Control
{
    private string _text = "";
    private Color _fill = Color.FromArgb(228, 238, 250);
    private Color _fore = Color.FromArgb(63, 86, 114);
    private Color _dot = Color.FromArgb(125, 148, 176);

    public PillView()
    {
        SetStyle(ControlStyles.UserPaint | ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer | ControlStyles.ResizeRedraw, true);
        TabStop = false;
    }

    public void SetState(string text, Color fill, Color fore, Color dot)
    {
        _text = text ?? "";
        _fill = fill;
        _fore = fore;
        _dot = dot;
        using (Graphics g = CreateGraphics())
        {
            SizeF sz = g.MeasureString(_text, Font);
            int w = (int)Math.Ceiling(sz.Width) + (int)Math.Round(44 * g.DpiX / 96.0);
            int h = (int)Math.Round(34 * g.DpiY / 96.0);
            if (Width != w || Height != h) Size = new Size(w, h);
        }
        Invalidate();
    }

    protected override void OnPaint(PaintEventArgs e)
    {
        Graphics g = e.Graphics;
        g.SmoothingMode = SmoothingMode.AntiAlias;
        float sx = g.DpiX / 96f;
        float sy = g.DpiY / 96f;
        RectangleF r = new RectangleF(0.5f, 0.5f, Width - 1f, Height - 1f);
        using (GraphicsPath path = Theme.RoundRect(r, r.Height / 2f))
        using (SolidBrush b = new SolidBrush(_fill))
            g.FillPath(b, path);
        float dot = 7f * sx;
        float dx = 13f * sx;
        float dy = (Height - dot) / 2f;
        using (SolidBrush b = new SolidBrush(_dot))
            g.FillEllipse(b, dx, dy, dot, dot);
        RectangleF textRect = new RectangleF(dx + dot + 7f * sx, 0, Width - (dx + dot + 7f * sx) - 8f * sx, Height);
        TextRenderer.DrawText(g, _text, Font, Rectangle.Round(textRect), _fore, TextFormatFlags.VerticalCenter | TextFormatFlags.Left | TextFormatFlags.EndEllipsis | TextFormatFlags.NoPadding);
    }
}

internal sealed class IdleView : Control
{
    public string TitleText = "等待手机投屏";
    public string SubText = "打开手机「无线投屏」，在设备列表中选择下方名称";
    public string DeviceName = "";
    public string PinText = "";
    public string ErrorText = "";
    public bool Starting = false;

    public IdleView()
    {
        SetStyle(ControlStyles.UserPaint | ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer | ControlStyles.ResizeRedraw, true);
        BackColor = Color.FromArgb(9, 16, 30);
    }

    protected override void OnPaint(PaintEventArgs e)
    {
        Graphics g = e.Graphics;
        g.SmoothingMode = SmoothingMode.AntiAlias;
        g.TextRenderingHint = System.Drawing.Text.TextRenderingHint.ClearTypeGridFit;
        float sx = g.DpiX / 96f;
        float sy = g.DpiY / 96f;
        Rectangle rect = ClientRectangle;

        using (LinearGradientBrush bg = new LinearGradientBrush(rect, Color.FromArgb(9, 16, 30), Color.FromArgb(16, 30, 54), 90f))
            g.FillRectangle(bg, rect);

        // 柔和的中心光晕
        using (GraphicsPath halo = new GraphicsPath())
        {
            float cx = Width / 2f, cy = Height * 0.40f;
            float radius = Math.Min(Width, Height) * 0.62f;
            halo.AddEllipse(cx - radius, cy - radius * 0.72f, radius * 2f, radius * 1.44f);
            using (PathGradientBrush pb = new PathGradientBrush(halo))
            {
                pb.CenterColor = Color.FromArgb(38, 10, 214, 255);
                pb.SurroundColors = new Color[] { Color.FromArgb(0, 10, 214, 255) };
                g.FillPath(pb, halo);
            }
        }

        // 装饰圆环
        using (Pen ring = new Pen(Color.FromArgb(18, 255, 255, 255), Math.Max(1f, 1f * sx)))
        {
            float cy = Height * 0.40f;
            float r1 = 92f * sx, r2 = 128f * sx;
            using (GraphicsPath p1 = new GraphicsPath()) { p1.AddEllipse(Width / 2f - r1, cy - r1, r1 * 2f, r1 * 2f); g.DrawPath(ring, p1); }
            using (GraphicsPath p2 = new GraphicsPath()) { p2.AddEllipse(Width / 2f - r2, cy - r2, r2 * 2f, r2 * 2f); g.DrawPath(ring, p2); }
        }

        // 接收端图标：显示器 + 无线波纹
        float iconW = 86f * sx, iconH = 60f * sy;
        float ix = Width / 2f - iconW / 2f, iy = Height * 0.40f - iconH * 0.52f;
        using (Pen stroke = new Pen(Color.FromArgb(235, 255, 255, 255), Math.Max(2f, 2.4f * sx)))
        using (Pen cyan = new Pen(Color.FromArgb(255, 10, 214, 255), Math.Max(2f, 2.6f * sx)))
        {
            stroke.StartCap = LineCap.Round; stroke.EndCap = LineCap.Round;
            cyan.StartCap = LineCap.Round; cyan.EndCap = LineCap.Round;
            RectangleF screen = new RectangleF(ix, iy, iconW, iconH);
            using (GraphicsPath sp = Theme.RoundRect(screen, 8f * sx))
                g.DrawPath(stroke, sp);
            g.DrawLine(stroke, ix + iconW * 0.34f, iy + iconH + 10f * sy, ix + iconW * 0.66f, iy + iconH + 10f * sy);
            g.DrawLine(stroke, ix + iconW * 0.5f, iy + iconH, ix + iconW * 0.5f, iy + iconH + 10f * sy);
            // 左下角无线投屏弧线
            float bx = ix + 17f * sx, by = iy + iconH - 13f * sy;
            g.DrawEllipse(cyan, bx - 2f * sx, by - 2f * sy, 4f * sx, 4f * sy);
            g.DrawArc(cyan, bx - 13f * sx, by - 13f * sy, 26f * sx, 26f * sy, 270f, 90f);
            g.DrawArc(cyan, bx - 24f * sx, by - 24f * sy, 48f * sx, 48f * sy, 270f, 90f);
        }

        float y = iy + iconH + 42f * sy;
        using (Font fTitle = new Font("Microsoft YaHei UI", 17F, FontStyle.Bold))
        using (Font fSub = new Font("Microsoft YaHei UI", 9.5F, FontStyle.Regular))
        using (Font fName = new Font("Microsoft YaHei UI", 13F, FontStyle.Bold))
        using (Font fSmall = new Font("Microsoft YaHei UI", 8.8F, FontStyle.Regular))
        {
            SizeF ts = g.MeasureString(TitleText, fTitle);
            RectangleF tr = new RectangleF(0, y, Width, ts.Height + 4);
            TextRenderer.DrawText(g, TitleText, fTitle, Rectangle.Round(tr), Color.FromArgb(245, 250, 255), TextFormatFlags.HorizontalCenter | TextFormatFlags.Top | TextFormatFlags.NoPadding);
            y += ts.Height + 8f * sy;

            if (ErrorText != "")
            {
                RectangleF er = new RectangleF(Width * 0.12f, y + 10f * sy, Width * 0.76f, 80f * sy);
                using (GraphicsPath ep = Theme.RoundRect(er, 12f * sx))
                using (SolidBrush eb = new SolidBrush(Color.FromArgb(62, 255, 92, 108)))
                    g.FillPath(eb, ep);
                TextRenderer.DrawText(g, ErrorText, fSub, Rectangle.Round(er), Color.FromArgb(255, 225, 229), TextFormatFlags.HorizontalCenter | TextFormatFlags.VerticalCenter | TextFormatFlags.WordBreak);
                return;
            }

            SizeF ss = g.MeasureString(SubText, fSub);
            RectangleF sr = new RectangleF(0, y, Width, ss.Height + 4);
            TextRenderer.DrawText(g, SubText, fSub, Rectangle.Round(sr), Color.FromArgb(166, 187, 214), TextFormatFlags.HorizontalCenter | TextFormatFlags.Top | TextFormatFlags.NoPadding);
            y += ss.Height + 18f * sy;

            if (DeviceName != "")
            {
                SizeF ns = g.MeasureString(DeviceName, fName);
                float pw = ns.Width + 42f * sx;
                float ph = ns.Height + 18f * sy;
                RectangleF pr = new RectangleF(Width / 2f - pw / 2f, y, pw, ph);
                using (GraphicsPath pp = Theme.RoundRect(pr, ph / 2f))
                using (SolidBrush pb = new SolidBrush(Color.FromArgb(34, 10, 214, 255)))
                using (Pen border = new Pen(Color.FromArgb(120, 10, 214, 255), Math.Max(1f, 1.2f * sx)))
                {
                    g.FillPath(pb, pp);
                    g.DrawPath(border, pp);
                }
                TextRenderer.DrawText(g, DeviceName, fName, Rectangle.Round(pr), Color.FromArgb(220, 247, 255), TextFormatFlags.HorizontalCenter | TextFormatFlags.VerticalCenter | TextFormatFlags.NoPadding);
                y += ph + 14f * sy;
            }

            if (PinText != "")
            {
                string pinLine = "配对码  " + PinText;
                using (Font fPin = new Font("Microsoft YaHei UI", 16F, FontStyle.Bold))
                {
                    SizeF ps = g.MeasureString(pinLine, fPin);
                    RectangleF rr = new RectangleF(0, y, Width, ps.Height + 4);
                    TextRenderer.DrawText(g, pinLine, fPin, Rectangle.Round(rr), Color.FromArgb(255, 214, 102), TextFormatFlags.HorizontalCenter | TextFormatFlags.Top | TextFormatFlags.NoPadding);
                    y += ps.Height + 8f * sy;
                }
            }

            if (Starting)
            {
                RectangleF br = new RectangleF(Width * 0.5f - 90f * sx, y + 2f * sy, 180f * sx, 6f * sy);
                using (GraphicsPath bp = Theme.RoundRect(br, 3f * sy))
                using (SolidBrush bb = new SolidBrush(Color.FromArgb(48, 10, 214, 255)))
                    g.FillPath(bb, bp);
            }

            string hint = "保持手机与电脑连接同一 Wi-Fi · 本接收器由光埠快传独立运行，不打开 Windows 自带接收器";
            SizeF hs = g.MeasureString(hint, fSmall);
            RectangleF hr = new RectangleF(Width * 0.08f, Math.Max(y + 16f * sy, Height - 42f * sy), Width * 0.84f, hs.Height + 4);
            TextRenderer.DrawText(g, hint, fSmall, Rectangle.Round(hr), Color.FromArgb(113, 139, 172), TextFormatFlags.HorizontalCenter | TextFormatFlags.Top | TextFormatFlags.EndEllipsis | TextFormatFlags.NoPadding);
        }
    }
}

internal static class Theme
{
    public static GraphicsPath RoundRect(RectangleF r, float radius)
    {
        GraphicsPath p = new GraphicsPath();
        float d = radius * 2f;
        if (d <= 0.1f) { p.AddRectangle(r); return p; }
        if (d > r.Width) d = r.Width;
        if (d > r.Height) d = r.Height;
        p.AddArc(r.X, r.Y, d, d, 180, 90);
        p.AddArc(r.Right - d, r.Y, d, d, 270, 90);
        p.AddArc(r.Right - d, r.Bottom - d, d, d, 0, 90);
        p.AddArc(r.X, r.Bottom - d, d, d, 90, 90);
        p.CloseFigure();
        return p;
    }
}

internal sealed class PillButton : Control
{
    private bool _hover;
    private bool _pressed;
    private readonly bool _primary;
    private readonly float _ui;

    public PillButton(string text, bool primary, float ui)
    {
        Text = text ?? "";
        _primary = primary;
        _ui = Math.Max(1f, ui);
        SetStyle(ControlStyles.UserPaint | ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer | ControlStyles.ResizeRedraw | ControlStyles.Selectable | ControlStyles.SupportsTransparentBackColor, true);
        Font = new Font("Microsoft YaHei UI", 9F);
        BackColor = Color.Transparent;
        Cursor = Cursors.Hand;
        TabStop = true;
    }

    protected override void OnMouseEnter(EventArgs e) { _hover = true; Invalidate(); base.OnMouseEnter(e); }
    protected override void OnMouseLeave(EventArgs e) { _hover = false; _pressed = false; Invalidate(); base.OnMouseLeave(e); }
    protected override void OnMouseDown(MouseEventArgs e) { if (e.Button == MouseButtons.Left) { _pressed = true; Invalidate(); } base.OnMouseDown(e); }
    protected override void OnMouseUp(MouseEventArgs e) { _pressed = false; Invalidate(); base.OnMouseUp(e); }
    protected override void OnEnabledChanged(EventArgs e) { Invalidate(); base.OnEnabledChanged(e); }

    protected override void OnPaint(PaintEventArgs e)
    {
        Graphics g = e.Graphics;
        g.SmoothingMode = SmoothingMode.AntiAlias;
        RectangleF r = new RectangleF(0.5f, 0.5f, Width - 1f, Height - 1f);
        Color fill, border, fore;
        if (!Enabled)
        {
            fill = Color.FromArgb(244, 247, 251);
            border = Color.FromArgb(228, 235, 244);
            fore = Color.FromArgb(165, 178, 195);
        }
        else if (_primary)
        {
            fill = _pressed ? Color.FromArgb(208, 232, 252) : (_hover ? Color.FromArgb(232, 245, 255) : Color.FromArgb(224, 242, 255));
            border = Color.FromArgb(142, 198, 241);
            fore = Color.FromArgb(12, 92, 158);
        }
        else
        {
            fill = _pressed ? Color.FromArgb(222, 238, 252) : (_hover ? Color.FromArgb(240, 248, 255) : Color.White);
            border = (Focused || _hover) ? Color.FromArgb(150, 196, 238) : Color.FromArgb(211, 229, 247);
            fore = Color.FromArgb(38, 62, 92);
        }
        using (GraphicsPath path = Theme.RoundRect(r, Math.Max(6f * _ui, Height * 0.32f)))
        using (SolidBrush b = new SolidBrush(fill))
            g.FillPath(b, path);
        using (GraphicsPath path = Theme.RoundRect(r, Math.Max(6f * _ui, Height * 0.32f)))
        using (Pen p = new Pen(border, Math.Max(1f, _ui)))
            g.DrawPath(p, path);
        Rectangle textRect = new Rectangle((int)(4 * _ui), 0, Math.Max(1, Width - (int)(8 * _ui)), Height);
        TextRenderer.DrawText(g, Text, Font, textRect, fore, TextFormatFlags.HorizontalCenter | TextFormatFlags.VerticalCenter | TextFormatFlags.EndEllipsis | TextFormatFlags.NoPadding);
    }
}

internal sealed class HdcResult
{
    public int ExitCode;
    public string Output = "";
    public bool TimedOut;
}

internal sealed class HdcBridge : IDisposable
{
    public event EventHandler StateChanged;
    public event Action<int, int, string> UploadProgress;
    public event Action<int, int, string> UploadFinished;

    private readonly object _sync = new object();
    private readonly object _cmdLock = new object();
    private readonly object _upLock = new object();
    private readonly string _hdcPath = "";
    private readonly string _demoLog = "";
    private readonly bool _demo;
    private readonly AutoResetEvent _wake = new AutoResetEvent(false);
    private readonly AutoResetEvent _cmdSignal = new AutoResetEvent(false);
    private readonly AutoResetEvent _upSignal = new AutoResetEvent(false);
    private readonly Queue<Func<string, string>> _cmdQueue = new Queue<Func<string, string>>();
    private readonly Queue<string> _upQueue = new Queue<string>();
    private Thread _pollThread;
    private Thread _cmdThread;
    private Thread _uploadThread;
    private bool _disposed;
    private bool _started;
    private string _target = "";
    private string _model = "";
    private string _lastError = "";
    private string _lastAddr = "";
    private int _screenW;
    private int _screenH;
    private bool _connecting;
    private int _lastScreenTick;
    private int _uploadOk;
    private int _uploadFail;
    private int _uploadTotal;
    private int _uploadProcessed;
    private string _uploadErr = "";

    public HdcBridge(bool demo)
    {
        _demo = demo;
        if (demo)
        {
            _hdcPath = "demo";
            _demoLog = Path.Combine(CastPaths.RunDir, "cast_demo_cmd.log");
            return;
        }
        string baseDir = AppDomain.CurrentDomain.BaseDirectory;
        string[] candidates = new string[]
        {
            Path.Combine(Path.Combine(baseDir, "hdc"), "hdc.exe"),
            Path.Combine(Path.Combine(Path.Combine(baseDir, "tools"), "hdc"), "hdc.exe"),
            Path.Combine(baseDir, "hdc.exe")
        };
        foreach (string c in candidates) { try { if (File.Exists(c)) { _hdcPath = c; break; } } catch { } }
        try
        {
            if (File.Exists(CastPaths.HdcAddrFile)) _lastAddr = File.ReadAllText(CastPaths.HdcAddrFile, Encoding.UTF8).Trim();
        }
        catch { }
    }

    public bool Available { get { return _demo || _hdcPath != ""; } }
    public bool IsConnected { get { lock (_sync) { return _target != ""; } } }
    public bool Connecting { get { lock (_sync) { return _connecting; } } }
    public string Target { get { lock (_sync) { return _target; } } }
    public string Model { get { lock (_sync) { return _model; } } }
    public int ScreenW { get { lock (_sync) { return _screenW; } } }
    public int ScreenH { get { lock (_sync) { return _screenH; } } }
    public string LastError { get { lock (_sync) { return _lastError; } } }
    public string LastAddress { get { lock (_sync) { return _lastAddr; } } }
    public string HdcPath { get { return _hdcPath; } }

    public void Start()
    {
        if (_disposed || _started || !Available) return;
        _started = true;
        _pollThread = new Thread(PollLoop);
        _pollThread.IsBackground = true;
        _pollThread.Start();
        _cmdThread = new Thread(CommandLoop);
        _cmdThread.IsBackground = true;
        _cmdThread.Start();
        _uploadThread = new Thread(UploadLoop);
        _uploadThread.IsBackground = true;
        _uploadThread.Start();
        string saved = LastAddress;
        if (saved != "")
        {
            ThreadPool.QueueUserWorkItem(delegate(object state)
            {
                try { Thread.Sleep(700); } catch { }
                if (!_disposed) RequestWirelessConnect(saved);
            });
        }
    }

    private void Raise()
    {
        EventHandler h = StateChanged;
        if (h != null) { try { h(this, EventArgs.Empty); } catch { } }
    }

    private static string QuoteWin(string s)
    {
        if (s == null) return "\"\"";
        return "\"" + s.Replace("\"", "\\\"") + "\"";
    }

    private static string PhoneQuote(string text)
    {
        if (text == null) text = "";
        return "'" + text.Replace("'", "'\\''") + "'";
    }

    private static string BuildShellArgs(string target, string shellCmd)
    {
        return "-t " + QuoteWin(target) + " shell " + shellCmd;
    }

    private static string BuildFileSendArgs(string target, string localPath, string remotePath)
    {
        return "-t " + QuoteWin(target) + " file send " + QuoteWin(localPath) + " " + QuoteWin(remotePath);
    }

    private void AppendDemoLog(string args)
    {
        try
        {
            Directory.CreateDirectory(CastPaths.RunDir);
            lock (_sync) { File.AppendAllText(_demoLog, args + "\n", new UTF8Encoding(false)); }
        }
        catch { }
    }

    private HdcResult DemoResult(string args)
    {
        AppendDemoLog(args);
        string o = "OK";
        if (args.IndexOf("list targets", StringComparison.Ordinal) >= 0) o = "DEMO";
        else if (args.IndexOf("const.product.model", StringComparison.Ordinal) >= 0) o = "HUAWEI Mate 70 Pro";
        else if (args.IndexOf("hidumper", StringComparison.Ordinal) >= 0) o = "render size: 1260x2720, physical screen resolution: 1260x2720";
        else if (args.IndexOf("tconn", StringComparison.Ordinal) >= 0) o = args.IndexOf("-remove", StringComparison.Ordinal) >= 0 ? "OK" : "Connect OK";
        else if (args.IndexOf("file send", StringComparison.Ordinal) >= 0) o = "FileTransfer finish, Size:1024, File...";
        HdcResult r = new HdcResult();
        r.ExitCode = 0;
        r.Output = o;
        r.TimedOut = false;
        return r;
    }

    private HdcResult RunHdc(string args, int timeoutMs)
    {
        if (_demo) return DemoResult(args);
        HdcResult r = new HdcResult();
        if (!Available)
        {
            r.ExitCode = -1;
            r.Output = "缺少 hdc 组件";
            return r;
        }
        try
        {
            ProcessStartInfo psi = new ProcessStartInfo(_hdcPath, args);
            psi.UseShellExecute = false;
            psi.CreateNoWindow = true;
            psi.RedirectStandardOutput = true;
            psi.RedirectStandardError = true;
            psi.StandardOutputEncoding = Encoding.UTF8;
            psi.StandardErrorEncoding = Encoding.UTF8;
            psi.WorkingDirectory = Path.GetDirectoryName(_hdcPath);
            using (Process p = Process.Start(psi))
            {
                if (p == null) { r.ExitCode = -1; r.Output = "无法启动 hdc"; return r; }
                Task<string> ot = p.StandardOutput.ReadToEndAsync();
                Task<string> et = p.StandardError.ReadToEndAsync();
                bool exited = p.WaitForExit(timeoutMs);
                if (!exited)
                {
                    try { p.Kill(); } catch { }
                    try { p.WaitForExit(1500); } catch { }
                }
                string so = "";
                string se = "";
                try { if (ot.Wait(2000)) so = ot.Result; } catch { }
                try { if (et.Wait(2000)) se = et.Result; } catch { }
                r.ExitCode = exited ? p.ExitCode : -1;
                r.TimedOut = !exited;
                r.Output = (so + (se != "" ? "\n" + se : "")).Trim();
                return r;
            }
        }
        catch (Exception ex)
        {
            r.ExitCode = -1;
            r.Output = ex.Message ?? "hdc 调用失败";
            return r;
        }
    }

    private List<string> ListTargets()
    {
        List<string> list = new List<string>();
        HdcResult r = RunHdc("list targets", 5000);
        string text = r.Output ?? "";
        string[] lines = text.Split(new char[] { '\r', '\n' }, StringSplitOptions.RemoveEmptyEntries);
        foreach (string raw in lines)
        {
            string line = raw.Trim();
            if (line == "" || line.StartsWith("[")) continue;
            string[] parts = line.Split(new char[] { ' ', '\t' }, StringSplitOptions.RemoveEmptyEntries);
            if (parts.Length == 0) continue;
            string key = parts[0].Trim();
            if (key == "") continue;
            if (Regex.IsMatch(key, @"^COM\d+$", RegexOptions.IgnoreCase)) continue;
            if (!list.Contains(key)) list.Add(key);
        }
        return list;
    }

    private string ShellQuery(string target, string shellCmd, int timeoutMs)
    {
        HdcResult r = RunHdc(BuildShellArgs(target, shellCmd), timeoutMs);
        return (r.Output ?? "").Trim();
    }

    private static string CleanQueryLine(string raw)
    {
        if (raw == null) return "";
        string[] lines = raw.Split(new char[] { '\r', '\n' }, StringSplitOptions.RemoveEmptyEntries);
        foreach (string rawLine in lines)
        {
            string line = rawLine.Trim();
            if (line == "") continue;
            if (line.IndexOf("[Fail]", StringComparison.OrdinalIgnoreCase) >= 0) continue;
            if (line.StartsWith("error", StringComparison.OrdinalIgnoreCase)) continue;
            return line;
        }
        return "";
    }

    private static bool ParseScreen(string text, out int w, out int h)
    {
        w = 0; h = 0;
        if (text == null || text == "") return false;
        string[] patterns = new string[]
        {
            @"render\s+size\s*:\s*(\d{2,5})\s*x\s*(\d{2,5})",
            @"physical\s+screen\s+resolution\s*:\s*(\d{2,5})\s*x\s*(\d{2,5})",
            @"activeMode\s*:\s*(\d{2,5})\s*x\s*(\d{2,5})",
            @"(\d{2,5})\s*x\s*(\d{2,5})"
        };
        foreach (string pat in patterns)
        {
            Match m = Regex.Match(text, pat, RegexOptions.IgnoreCase);
            if (m.Success)
            {
                int pw, ph;
                if (int.TryParse(m.Groups[1].Value, out pw) && int.TryParse(m.Groups[2].Value, out ph) && pw >= 200 && ph >= 200)
                {
                    w = pw; h = ph;
                    return true;
                }
            }
        }
        return false;
    }

    private void QueryScreenSize(string target, out int w, out int h)
    {
        w = 0; h = 0;
        string[] cmds = new string[]
        {
            "hidumper -s RenderService -a screen",
            "hidumper -s 10 -a screen"
        };
        foreach (string cmd in cmds)
        {
            string o = ShellQuery(target, cmd, 5000);
            if (ParseScreen(o, out w, out h)) return;
        }
        w = 0; h = 0;
    }

    private void ConnectTo(string target)
    {
        string model = CleanQueryLine(ShellQuery(target, "param get const.product.model", 5000));
        if (model == "") model = CleanQueryLine(ShellQuery(target, "param get const.product.marketname", 5000));
        if (model == "") model = target;
        if (model.Length > 24) model = model.Substring(0, 24);
        int w = 0; int h = 0;
        QueryScreenSize(target, out w, out h);
        lock (_sync)
        {
            _target = target;
            _model = model;
            _screenW = w;
            _screenH = h;
            _lastError = "";
            _lastScreenTick = Environment.TickCount;
        }
        Raise();
        _wake.Set();
    }

    private void SetDisconnected(string error)
    {
        lock (_sync)
        {
            _target = "";
            _model = "";
            _screenW = 0;
            _screenH = 0;
            if (error != null) _lastError = error;
        }
        Raise();
    }

    private void RefreshScreen(string target)
    {
        int w = 0; int h = 0;
        QueryScreenSize(target, out w, out h);
        bool changed = false;
        lock (_sync)
        {
            if (w > 0 && h > 0 && (w != _screenW || h != _screenH))
            {
                _screenW = w; _screenH = h; changed = true;
            }
            _lastScreenTick = Environment.TickCount;
        }
        if (changed) Raise();
    }

    private void PollLoop()
    {
        while (!_disposed)
        {
            string cur = Target;
            List<string> targets = ListTargets();
            string next = "";
            if (cur != "") { if (targets.Contains(cur)) next = cur; }
            else if (targets.Count > 0) next = targets[0];
            if (next != cur)
            {
                if (next == "") SetDisconnected("手机调试连接已断开");
                else ConnectTo(next);
            }
            else if (cur != "")
            {
                int last = 0;
                lock (_sync) { last = _lastScreenTick; }
                if (unchecked(Environment.TickCount - last) > 15000) RefreshScreen(cur);
            }
            _wake.WaitOne(cur == "" ? 8000 : 6000);
        }
    }

    private static string NormalizeAddr(string raw)
    {
        if (raw == null) return "";
        string s = raw.Trim();
        s = s.Replace("：", ":").Replace("，", ",");
        if (s.StartsWith("http://", StringComparison.OrdinalIgnoreCase)) s = s.Substring(7);
        if (s.StartsWith("https://", StringComparison.OrdinalIgnoreCase)) s = s.Substring(8);
        s = s.TrimEnd('/');
        int sp = s.IndexOf(' ');
        if (sp > 0) s = s.Substring(0, sp).Trim();
        foreach (char c in s) { if (char.IsWhiteSpace(c)) return ""; }
        int colon = s.LastIndexOf(':');
        if (colon <= 0 || colon == s.Length - 1) return "";
        int port;
        if (!int.TryParse(s.Substring(colon + 1), out port) || port < 1 || port > 65535) return "";
        return s;
    }

    public void RequestWirelessConnect(string rawAddr)
    {
        if (_disposed || !Available) return;
        if (_demo)
        {
            lock (_sync) { _connecting = true; _lastError = ""; }
            Raise();
            try { Thread.Sleep(150); } catch { }
            lock (_sync) { _connecting = false; _lastAddr = "DEMO"; }
            ConnectTo("DEMO");
            return;
        }
        string addr = NormalizeAddr(rawAddr);
        if (addr == "")
        {
            lock (_sync) { _lastError = "地址格式不对，请输入手机显示的 IP:端口"; }
            Raise();
            return;
        }
        lock (_sync) { if (_connecting) return; _connecting = true; _lastError = ""; }
        Raise();
        ThreadPool.QueueUserWorkItem(delegate(object state)
        {
            HdcResult r = RunHdc("tconn " + addr, 12000);
            List<string> after = ListTargets();
            bool ok = after.Contains(addr) || r.Output.IndexOf("Connect OK", StringComparison.OrdinalIgnoreCase) >= 0;
            string err = "";
            if (!ok)
            {
                if (r.TimedOut) err = "连接超时，请确认手机与电脑在同一 Wi-Fi";
                else
                {
                    string line = CleanQueryLine(r.Output);
                    err = line != "" ? ("连接失败：" + (line.Length > 80 ? line.Substring(0, 80) : line)) : "连接失败，请确认 IP:端口 与无线调试已开启";
                }
            }
            lock (_sync)
            {
                _connecting = false;
                if (ok) { _lastAddr = addr; _lastError = ""; }
                else _lastError = err;
            }
            if (ok)
            {
                try { Directory.CreateDirectory(CastPaths.RunDir); File.WriteAllText(CastPaths.HdcAddrFile, addr, new UTF8Encoding(false)); } catch { }
                if (Target != addr) ConnectTo(addr);
                _wake.Set();
            }
            Raise();
        });
    }

    public void RequestRefresh()
    {
        if (_disposed) return;
        _wake.Set();
        Raise();
    }

    public void Disconnect()
    {
        string cur = Target;
        if (cur == "") return;
        if (!_demo && cur.IndexOf(':') > 0) RunHdc("tconn " + cur + " -remove", 5000);
        SetDisconnected("");
        _wake.Set();
    }

    private void Enqueue(Func<string, string> build)
    {
        if (!Available || _disposed) return;
        lock (_cmdLock) { _cmdQueue.Enqueue(build); }
        _cmdSignal.Set();
    }

    private void CommandLoop()
    {
        while (!_disposed)
        {
            Func<string, string> job = null;
            lock (_cmdLock) { if (_cmdQueue.Count > 0) job = _cmdQueue.Dequeue(); }
            if (job == null) { _cmdSignal.WaitOne(400); continue; }
            string target = Target;
            if (target == "") continue;
            try { RunHdc(job(target), 8000); } catch { }
        }
    }

    public void Tap(int x, int y)
    {
        Enqueue(delegate(string t) { return BuildShellArgs(t, "uitest uiInput click " + x + " " + y); });
    }

    public void LongClick(int x, int y)
    {
        Enqueue(delegate(string t) { return BuildShellArgs(t, "uitest uiInput longClick " + x + " " + y); });
    }

    public void Swipe(int x1, int y1, int x2, int y2, int velocity)
    {
        int v = Math.Max(200, Math.Min(40000, velocity));
        Enqueue(delegate(string t) { return BuildShellArgs(t, "uitest uiInput swipe " + x1 + " " + y1 + " " + x2 + " " + y2 + " " + v); });
    }

    public void Drag(int x1, int y1, int x2, int y2, int velocity)
    {
        int v = Math.Max(200, Math.Min(40000, velocity));
        Enqueue(delegate(string t) { return BuildShellArgs(t, "uitest uiInput drag " + x1 + " " + y1 + " " + x2 + " " + y2 + " " + v); });
    }

    public void Key(string keyName)
    {
        if (string.IsNullOrEmpty(keyName)) return;
        Enqueue(delegate(string t) { return BuildShellArgs(t, "uitest uiInput keyEvent " + keyName); });
    }

    public void InputText(string text)
    {
        if (text == null || text == "") return;
        string q = PhoneQuote(text);
        Enqueue(delegate(string t) { return BuildShellArgs(t, "uitest uiInput text " + q); });
    }

    private static void CollectFiles(string dir, List<string> files, int limit)
    {
        if (files.Count >= limit) return;
        try
        {
            foreach (string f in Directory.GetFiles(dir))
            {
                if (files.Count >= limit) return;
                files.Add(f);
            }
            foreach (string d in Directory.GetDirectories(dir))
            {
                if (files.Count >= limit) return;
                try
                {
                    FileAttributes attr = File.GetAttributes(d);
                    if ((attr & FileAttributes.ReparsePoint) != 0) continue;
                }
                catch { continue; }
                CollectFiles(d, files, limit);
            }
        }
        catch { }
    }

    public int QueueUploads(string[] paths)
    {
        List<string> files = new List<string>();
        if (paths != null)
        {
            foreach (string p in paths)
            {
                if (string.IsNullOrEmpty(p)) continue;
                try
                {
                    if (File.Exists(p)) files.Add(p);
                    else if (Directory.Exists(p)) CollectFiles(p, files, 2000);
                }
                catch { }
            }
        }
        if (files.Count == 0) return 0;
        lock (_upLock)
        {
            foreach (string f in files) _upQueue.Enqueue(f);
            _uploadTotal += files.Count;
        }
        _upSignal.Set();
        return files.Count;
    }

    private static bool IsFileSendOk(HdcResult r)
    {
        if (r == null || r.TimedOut) return false;
        string o = r.Output ?? "";
        if (o.IndexOf("[Fail]", StringComparison.OrdinalIgnoreCase) >= 0) return false;
        return o.IndexOf("FileTransfer finish", StringComparison.OrdinalIgnoreCase) >= 0;
    }

    private static string UploadErrorText(HdcResult a, HdcResult b)
    {
        if ((a != null && a.TimedOut) || (b != null && b.TimedOut)) return "上传超时";
        HdcResult pick = b != null ? b : a;
        if (pick == null) return "上传失败";
        string line = CleanQueryLine(pick.Output ?? "");
        if (line == "") return "上传失败";
        if (line.Length > 90) line = line.Substring(0, 90);
        return line;
    }

    private void UploadLoop()
    {
        while (!_disposed)
        {
            string file = null;
            int total = 0;
            int done = 0;
            lock (_upLock)
            {
                if (_upQueue.Count > 0)
                {
                    file = _upQueue.Dequeue();
                    _uploadProcessed++;
                    total = _uploadTotal;
                    done = _uploadProcessed;
                }
            }
            if (file == null) { _upSignal.WaitOne(400); continue; }
            Action<int, int, string> pp = UploadProgress;
            if (pp != null) { try { pp(done, total, Path.GetFileName(file)); } catch { } }

            string target = Target;
            bool ok = false;
            string err = "";
            if (target == "")
            {
                err = "手机调试连接已断开";
            }
            else
            {
                long size = 0;
                try { FileInfo fi = new FileInfo(file); if (fi.Exists) size = fi.Length; } catch { }
                long to = 60000L + Math.Min(1740000L, (size / (1024L * 1024L)) * 8000L);
                int timeout = (int)Math.Max(60000L, Math.Min(1800000L, to));
                HdcResult r1 = RunHdc(BuildFileSendArgs(target, file, "/storage/emulated/0/Download/"), timeout);
                ok = IsFileSendOk(r1);
                if (!ok)
                {
                    HdcResult r2 = RunHdc(BuildFileSendArgs(target, file, "/storage/media/100/local/files/Docs/Download/"), timeout);
                    if (IsFileSendOk(r2)) ok = true;
                    else err = UploadErrorText(r1, r2);
                }
            }

            bool finished = false;
            int okc = 0; int failc = 0; string ferr = "";
            lock (_upLock)
            {
                if (ok) _uploadOk++;
                else { _uploadFail++; _uploadErr = err; }
                if (_upQueue.Count == 0 && _uploadProcessed >= _uploadTotal)
                {
                    finished = true;
                    okc = _uploadOk; failc = _uploadFail; ferr = _uploadErr;
                    _uploadOk = 0; _uploadFail = 0; _uploadTotal = 0; _uploadProcessed = 0; _uploadErr = "";
                }
            }
            if (finished)
            {
                Action<int, int, string> ff = UploadFinished;
                if (ff != null) { try { ff(okc, failc, ferr); } catch { } }
            }
        }
    }

    public void Dispose()
    {
        _disposed = true;
        try { _wake.Set(); } catch { }
        try { _cmdSignal.Set(); } catch { }
        try { _upSignal.Set(); } catch { }
    }
}

internal sealed class ConnectDialog : Form
{
    private readonly HdcBridge _bridge;
    private readonly float _ui;
    private readonly bool _autoCloseOnConnect;
    private readonly bool _startedConnected;
    private bool _autoClosed;
    private Panel _statusCard;
    private Label _statusLabel;
    private Label _stepsLabel;
    private Label _addrLabel;
    private TextBox _addrBox;
    private PillButton _btnWireless;
    private PillButton _btnRefresh;
    private PillButton _btnDisconnect;
    private PillButton _btnClose;
    private Label _tipLabel;

    public ConnectDialog(HdcBridge bridge, bool autoCloseOnConnect = false)
    {
        _bridge = bridge;
        _autoCloseOnConnect = autoCloseOnConnect;
        _startedConnected = bridge != null && bridge.IsConnected;
        using (Graphics g = CreateGraphics()) { _ui = Math.Max(1f, g.DpiX / 96f); }
        Text = "连接手机 · 协同控制";
        AutoScaleMode = AutoScaleMode.None;
        Font = new Font("Microsoft YaHei UI", 9F);
        BackColor = Color.FromArgb(245, 249, 255);
        FormBorderStyle = FormBorderStyle.FixedDialog;
        MaximizeBox = false;
        MinimizeBox = false;
        ShowInTaskbar = false;
        StartPosition = FormStartPosition.CenterParent;
        ClientSize = new Size(S(520), S(456));
        KeyPreview = true;
        KeyDown += delegate(object s, KeyEventArgs e) { if (e.KeyCode == Keys.Escape) { Close(); e.Handled = true; } };
        try { Icon = Icon.ExtractAssociatedIcon(Application.ExecutablePath); } catch { }
        BuildUi();
        if (_bridge != null) _bridge.StateChanged += OnBridgeState;
        FormClosed += delegate
        {
            if (_bridge != null) _bridge.StateChanged -= OnBridgeState;
        };
        RefreshState();
    }

    private int S(int v) { return (int)Math.Round(v * _ui); }

    private void BuildUi()
    {
        Label title = new Label();
        title.Text = "连接手机 · 自研协同控制";
        title.Font = new Font("Microsoft YaHei UI", 14F, FontStyle.Bold);
        title.ForeColor = Color.FromArgb(17, 31, 53);
        title.SetBounds(S(24), S(18), S(472), S(30));
        Controls.Add(title);

        Label sub = new Label();
        sub.Text = "投屏画面走自研 Miracast 接收，键鼠控制与文件上传走 HDC 独立通道";
        sub.Font = new Font("Microsoft YaHei UI", 8.8F);
        sub.ForeColor = Color.FromArgb(99, 118, 143);
        sub.SetBounds(S(24), S(50), S(472), S(20));
        Controls.Add(sub);

        _statusCard = new Panel();
        _statusCard.BackColor = Color.White;
        _statusCard.SetBounds(S(24), S(80), S(472), S(54));
        Controls.Add(_statusCard);

        _statusLabel = new Label();
        _statusLabel.AutoSize = false;
        _statusLabel.TextAlign = ContentAlignment.MiddleLeft;
        _statusLabel.Font = new Font("Microsoft YaHei UI", 9.5F, FontStyle.Bold);
        _statusLabel.ForeColor = Color.FromArgb(70, 90, 116);
        _statusLabel.SetBounds(S(14), S(8), S(444), S(38));
        _statusCard.Controls.Add(_statusLabel);

        Panel stepsCard = new Panel();
        stepsCard.BackColor = Color.White;
        stepsCard.SetBounds(S(24), S(144), S(472), S(122));
        Controls.Add(stepsCard);

        _stepsLabel = new Label();
        _stepsLabel.AutoSize = false;
        _stepsLabel.Text =
            "开启方式（只需设置一次）：\r\n" +
            "1. 手机「设置 > 关于手机」连续点击版本号 7 次，开启开发者选项\r\n" +
            "2. 进入「设置 > 系统 > 开发者选项」，打开「USB 调试」或「无线调试」\r\n" +
            "3. USB 连接：插上数据线，在手机弹窗点「始终信任」即可自动识别\r\n" +
            "4. 无线连接：把无线调试页显示的 IP:端口 填到下方，点「无线连接」";
        _stepsLabel.Font = new Font("Microsoft YaHei UI", 9F);
        _stepsLabel.ForeColor = Color.FromArgb(54, 74, 100);
        _stepsLabel.SetBounds(S(14), S(10), S(444), S(104));
        stepsCard.Controls.Add(_stepsLabel);

        _addrLabel = new Label();
        _addrLabel.Text = "无线调试地址（IP:端口，例如 192.168.1.100:37123）";
        _addrLabel.Font = new Font("Microsoft YaHei UI", 8.8F);
        _addrLabel.ForeColor = Color.FromArgb(84, 107, 136);
        _addrLabel.SetBounds(S(24), S(278), S(472), S(20));
        Controls.Add(_addrLabel);

        _addrBox = new TextBox();
        _addrBox.Font = new Font("Microsoft YaHei UI", 10.5F);
        _addrBox.ForeColor = Color.FromArgb(26, 44, 68);
        _addrBox.BackColor = Color.White;
        _addrBox.BorderStyle = BorderStyle.FixedSingle;
        _addrBox.SetBounds(S(24), S(302), S(472), S(30));
        if (_bridge != null) _addrBox.Text = _bridge.LastAddress;
        Controls.Add(_addrBox);

        int by = S(350);
        int bh = S(36);
        _btnWireless = new PillButton("无线连接", true, _ui);
        _btnWireless.SetBounds(S(24), by, S(104), bh);
        _btnWireless.Click += delegate { if (_bridge != null) { _bridge.RequestWirelessConnect(_addrBox.Text); RefreshState(); } };
        Controls.Add(_btnWireless);

        _btnRefresh = new PillButton("刷新设备", false, _ui);
        _btnRefresh.SetBounds(S(138), by, S(92), bh);
        _btnRefresh.Click += delegate { if (_bridge != null) { _bridge.RequestRefresh(); RefreshState(); } };
        Controls.Add(_btnRefresh);

        _btnDisconnect = new PillButton("断开连接", false, _ui);
        _btnDisconnect.SetBounds(S(240), by, S(92), bh);
        _btnDisconnect.Click += delegate { if (_bridge != null) { _bridge.Disconnect(); RefreshState(); } };
        Controls.Add(_btnDisconnect);

        _btnClose = new PillButton("关闭", false, _ui);
        _btnClose.SetBounds(S(342), by, S(72), bh);
        _btnClose.Click += delegate { Close(); };
        Controls.Add(_btnClose);

        _tipLabel = new Label();
        _tipLabel.Text = "提示：需要保持手机调试授权；拔掉数据线或关闭无线调试后会显示未连接。";
        _tipLabel.Font = new Font("Microsoft YaHei UI", 8.3F);
        _tipLabel.ForeColor = Color.FromArgb(120, 140, 165);
        _tipLabel.SetBounds(S(24), S(402), S(472), S(34));
        Controls.Add(_tipLabel);
    }

    private void OnBridgeState(object sender, EventArgs e)
    {
        if (IsDisposed || !IsHandleCreated) return;
        if (_autoCloseOnConnect && !_startedConnected && !_autoClosed && _bridge != null && _bridge.IsConnected)
        {
            _autoClosed = true;
            try
            {
                BeginInvoke(new Action(delegate
                {
                    if (IsDisposed) return;
                    try { DialogResult = DialogResult.OK; } catch { }
                    Close();
                }));
            }
            catch { }
            return;
        }
        try { BeginInvoke(new Action(RefreshState)); } catch { }
    }

    private void RefreshState()
    {
        if (_bridge == null) return;
        if (!_bridge.Available)
        {
            _statusLabel.Text = "● 缺少 HDC 组件（hdc\\hdc.exe），无法启用协同控制";
            _statusLabel.ForeColor = Color.FromArgb(180, 62, 72);
        }
        else if (_bridge.Connecting)
        {
            _statusLabel.Text = "● 正在连接手机…";
            _statusLabel.ForeColor = Color.FromArgb(30, 108, 180);
        }
        else if (_bridge.IsConnected)
        {
            string extra = "";
            if (_bridge.ScreenW > 0 && _bridge.ScreenH > 0) extra = " · " + _bridge.ScreenW + "×" + _bridge.ScreenH;
            _statusLabel.Text = "● 已连接：" + _bridge.Model + extra;
            _statusLabel.ForeColor = Color.FromArgb(24, 118, 70);
        }
        else
        {
            string err = _bridge.LastError;
            _statusLabel.Text = err != "" ? ("● 未连接：" + err) : "● 未连接：开启手机 USB 调试或无线调试后连接";
            _statusLabel.ForeColor = Color.FromArgb(142, 90, 34);
        }
        _btnWireless.Enabled = _bridge.Available && !_bridge.Connecting;
        _btnRefresh.Enabled = _bridge.Available && !_bridge.Connecting;
        _btnDisconnect.Enabled = _bridge.IsConnected && !_bridge.Connecting;
        _addrBox.Enabled = _bridge.Available && !_bridge.Connecting;
    }
}

internal sealed class TextInputDialog : Form
{
    private readonly float _ui;
    private TextBox _box;
    public string InputText { get { return _box != null ? _box.Text : ""; } }

    public TextInputDialog()
    {
        using (Graphics g = CreateGraphics()) { _ui = Math.Max(1f, g.DpiX / 96f); }
        Text = "向手机输入文字";
        AutoScaleMode = AutoScaleMode.None;
        Font = new Font("Microsoft YaHei UI", 9F);
        BackColor = Color.FromArgb(245, 249, 255);
        FormBorderStyle = FormBorderStyle.FixedDialog;
        MaximizeBox = false;
        MinimizeBox = false;
        ShowInTaskbar = false;
        StartPosition = FormStartPosition.CenterParent;
        ClientSize = new Size(S(440), S(206));
        try { Icon = Icon.ExtractAssociatedIcon(Application.ExecutablePath); } catch { }

        Label title = new Label();
        title.Text = "向手机当前输入框发送文字";
        title.Font = new Font("Microsoft YaHei UI", 12.5F, FontStyle.Bold);
        title.ForeColor = Color.FromArgb(17, 31, 53);
        title.SetBounds(S(22), S(16), S(396), S(28));
        Controls.Add(title);

        Label tip = new Label();
        tip.Text = "请先在投屏画面中点击手机的输入框，再在这里输入文字并发送。";
        tip.Font = new Font("Microsoft YaHei UI", 8.6F);
        tip.ForeColor = Color.FromArgb(99, 118, 143);
        tip.SetBounds(S(22), S(46), S(396), S(20));
        Controls.Add(tip);

        _box = new TextBox();
        _box.Font = new Font("Microsoft YaHei UI", 10.5F);
        _box.ForeColor = Color.FromArgb(26, 44, 68);
        _box.BackColor = Color.White;
        _box.BorderStyle = BorderStyle.FixedSingle;
        _box.SetBounds(S(22), S(80), S(396), S(30));
        Controls.Add(_box);

        PillButton send = new PillButton("发送到手机", true, _ui);
        send.SetBounds(S(238), S(136), S(104), S(36));
        send.Click += delegate { DialogResult = DialogResult.OK; Close(); };
        Controls.Add(send);

        PillButton cancel = new PillButton("取消", false, _ui);
        cancel.SetBounds(S(352), S(136), S(66), S(36));
        cancel.Click += delegate { DialogResult = DialogResult.Cancel; Close(); };
        Controls.Add(cancel);

        KeyPreview = true;
        KeyDown += delegate(object s, KeyEventArgs e)
        {
            if (e.KeyCode == Keys.Enter) { DialogResult = DialogResult.OK; Close(); e.Handled = true; }
            else if (e.KeyCode == Keys.Escape) { DialogResult = DialogResult.Cancel; Close(); e.Handled = true; }
        };
        Shown += delegate { try { _box.Focus(); } catch { } };
    }

    private int S(int v) { return (int)Math.Round(v * _ui); }
}

internal sealed class CastForm : Form
{
    public const string WindowTitle = "光埠快传 · 无线投屏";

    private readonly string _previewPath;
    private readonly float _ui;
    private readonly bool _demoHdc;

    private Panel _header;
    private Panel _ctrlBar;
    private Panel _videoWrap;
    private Panel _videoHost;
    private Panel _footer;
    private IdleView _idle;
    private PictureBox _iconBox;
    private Label _titleLabel;
    private Label _subLabel;
    private Label _qualityLabel;
    private QualityPicker _qualityBox;
    private PillView _pill;
    private PillView _hdcPill;
    private Label _ctrlHint;
    private PillButton _btnConnect;
    private PillButton _btnBack;
    private PillButton _btnHome;
    private PillButton _btnText;
    private HdcBridge _hdc;
    private NativeMethods.SubclassProc _islandSubclass;
    private string _noticeText = "";
    private DateTime _noticeUntil = DateTime.MinValue;
    private bool _pointerDown;
    private double _pointerDownX;
    private double _pointerDownY;
    private double _pointerLastX;
    private double _pointerLastY;
    private DateTime _pointerDownTime = DateTime.MinValue;
    private int _lastWheelTick;
    private string _lastDropKey = "";
    private int _lastDropTick;

    private WindowsXamlManager _xamlManager;
    private DesktopWindowXamlSource _xamlSource;
    private IntPtr _islandHwnd = IntPtr.Zero;
    private Windows.UI.Xaml.Controls.MediaPlayerElement _player;
    private Windows.UI.Xaml.Controls.Grid _xamlRoot;

    private MiracastReceiver _receiver;
    private MiracastReceiverSession _session;
    private MiracastReceiverConnection _connection;
    private string _friendlyName = "";
    private string _state = "starting";
    private string _device = "";
    private string _pin = "";
    private string _lastError = "";
    private bool _suggested;
    private string _suggestedText = "";
    private int _suggestedW;
    private int _suggestedH;
    private int _suggestedMbps;
    private string _previewLabel = "";

    private readonly QualityPreset[] _presets = new QualityPreset[]
    {
        new QualityPreset("standard", "标准 720P", "标准 · 720P / 8 Mbps", 1280, 720, 8),
        new QualityPreset("high", "高清 1080P", "高清 · 1080P / 16 Mbps", 1920, 1080, 16),
        new QualityPreset("ultra", "超清 1080P", "超清 · 1080P / 24 Mbps", 1920, 1080, 24),
        new QualityPreset("extreme", "极致 2K", "极致 · 2K / 36 Mbps", 2560, 1440, 36)
    };
    private QualityPreset _preset;
    private System.Windows.Forms.Timer _timer;
    private long _lastStateWriteTick;
    private long _quickPendingSince;
    private bool _quickDialogOpen;
    private long _lastActionCheckTick;

    public CastForm(string previewPath, bool demoHdc)
    {
        _previewPath = previewPath ?? "";
        _demoHdc = demoHdc;
        using (Graphics g = CreateGraphics()) { _ui = Math.Max(1f, g.DpiX / 96f); }
        _preset = _presets[0]; // 默认标准 720P / 8 Mbps：无线投屏优先低延迟、少卡顿
        LoadPrefs();

        Text = WindowTitle;
        AutoScaleMode = AutoScaleMode.None;
        Font = new Font("Microsoft YaHei UI", 9F);
        BackColor = Color.FromArgb(245, 249, 255);
        StartPosition = FormStartPosition.CenterScreen;
        ClientSize = new Size(S(1000), S(680));
        MinimumSize = new Size(S(820), S(540));
        DoubleBuffered = true;
        AllowDrop = true;
        try { Icon = Icon.ExtractAssociatedIcon(Application.ExecutablePath); } catch { }
        BuildUi();

        _hdc = new HdcBridge(demoHdc);
        _hdc.StateChanged += delegate { RunOnUi(delegate { RefreshControlUi(true); }); };
        _hdc.UploadProgress += delegate(int done, int total, string name)
        {
            RunOnUi(delegate { ShowNotice("正在上传 " + done + "/" + total + " · " + name + " → 手机「下载」", 30); });
        };
        _hdc.UploadFinished += delegate(int ok, int fail, string err)
        {
            RunOnUi(delegate
            {
                if (fail > 0 && ok == 0) ShowNotice("上传失败：" + err, 10);
                else if (fail > 0) ShowNotice("上传完成：" + ok + " 个成功，" + fail + " 个失败（" + err + "）", 12);
                else ShowNotice("已上传 " + ok + " 个文件到手机「文件管理 > 下载」", 8);
            });
        };
    }

    private int S(int v) { return (int)Math.Round(v * _ui); }

    private void BuildUi()
    {
        _header = new ChromePanel(this, true);
        _header.Paint += delegate(object s, PaintEventArgs e) { PaintHeader(e.Graphics); };
        _ctrlBar = new Panel();
        _ctrlBar.BackColor = Color.FromArgb(250, 252, 255);
        _ctrlBar.Paint += delegate(object s, PaintEventArgs e)
        {
            using (Pen line = new Pen(Color.FromArgb(226, 237, 248), Math.Max(1f, _ui)))
                e.Graphics.DrawLine(line, 0, _ctrlBar.Height - 1, _ctrlBar.Width, _ctrlBar.Height - 1);
        };
        _videoWrap = new Panel();
        _videoWrap.BackColor = Color.FromArgb(245, 249, 255);
        _videoWrap.Padding = new Padding(S(18), S(2), S(18), S(10));
        _videoHost = new Panel();
        _videoHost.Dock = DockStyle.Fill;
        _videoHost.BackColor = Color.FromArgb(9, 16, 30);
        _videoHost.Resize += delegate { ResizeIsland(); };
        _idle = new IdleView();
        _idle.Dock = DockStyle.Fill;
        _videoHost.Controls.Add(_idle);
        _videoWrap.Controls.Add(_videoHost);

        _footer = new ChromePanel(this, false);
        _footer.Paint += delegate(object s, PaintEventArgs e) { PaintFooter(e.Graphics); };

        Controls.Add(_videoWrap);
        Controls.Add(_footer);
        Controls.Add(_ctrlBar);
        Controls.Add(_header);
        _videoWrap.BringToFront();

        _iconBox = new PictureBox();
        _iconBox.SizeMode = PictureBoxSizeMode.Zoom;
        _iconBox.BackColor = Color.FromArgb(250, 252, 255);
        try
        {
            using (Icon ic = Icon.ExtractAssociatedIcon(Application.ExecutablePath))
            {
                if (ic != null) _iconBox.Image = ic.ToBitmap();
            }
        }
        catch { }
        _header.Controls.Add(_iconBox);

        _titleLabel = new Label();
        _titleLabel.Text = "光埠快传 · 无线投屏";
        _titleLabel.Font = new Font("Microsoft YaHei UI", 14F, FontStyle.Bold);
        _titleLabel.ForeColor = Color.FromArgb(17, 31, 53);
        _titleLabel.AutoSize = false;
        _titleLabel.BackColor = Color.FromArgb(250, 252, 255);
        _titleLabel.TextAlign = ContentAlignment.MiddleLeft;
        _header.Controls.Add(_titleLabel);

        _subLabel = new Label();
        _subLabel.Text = "自研 Miracast 接收 · 独立解码 · 自研协同控制（HDC）";
        _subLabel.Font = new Font("Microsoft YaHei UI", 8.5F, FontStyle.Regular);
        _subLabel.ForeColor = Color.FromArgb(99, 118, 143);
        _subLabel.AutoSize = false;
        _subLabel.BackColor = Color.FromArgb(250, 252, 255);
        _subLabel.TextAlign = ContentAlignment.MiddleLeft;
        _header.Controls.Add(_subLabel);

        _qualityLabel = new Label();
        _qualityLabel.Text = "画质建议";
        _qualityLabel.Font = new Font("Microsoft YaHei UI", 8.8F, FontStyle.Regular);
        _qualityLabel.ForeColor = Color.FromArgb(99, 118, 143);
        _qualityLabel.AutoSize = false;
        _qualityLabel.BackColor = Color.FromArgb(250, 252, 255);
        _qualityLabel.TextAlign = ContentAlignment.MiddleRight;
        _header.Controls.Add(_qualityLabel);

        int startIdx = 0;
        for (int i = 0; i < _presets.Length; i++) if (_presets[i] == _preset) { startIdx = i; break; }
        _qualityBox = new QualityPicker(_presets, startIdx, _ui);
        _qualityBox.Font = new Font("Microsoft YaHei UI", 9F);
        _qualityBox.SelectedChanged += delegate
        {
            QualityPreset p = _qualityBox.Selected;
            if (p == null) return;
            _preset = p;
            SavePrefs();
            if (_connection != null) ApplyQuality(_connection);
            UpdateUi();
            WriteState();
        };
        _header.Controls.Add(_qualityBox);

        _pill = new PillView();
        _pill.Font = new Font("Microsoft YaHei UI", 9F, FontStyle.Bold);
        _header.Controls.Add(_pill);

        _hdcPill = new PillView();
        _hdcPill.Font = new Font("Microsoft YaHei UI", 8.8F, FontStyle.Bold);
        _hdcPill.Cursor = Cursors.Hand;
        _hdcPill.Click += delegate { OpenConnectDialog(); };
        _ctrlBar.Controls.Add(_hdcPill);

        _ctrlHint = new Label();
        _ctrlHint.AutoSize = false;
        _ctrlHint.AutoEllipsis = true;
        _ctrlHint.BackColor = Color.FromArgb(250, 252, 255);
        _ctrlHint.ForeColor = Color.FromArgb(99, 118, 143);
        _ctrlHint.Font = new Font("Microsoft YaHei UI", 8.6F);
        _ctrlHint.TextAlign = ContentAlignment.MiddleLeft;
        _ctrlHint.Text = "开启手机 USB/无线调试并连接后，可键鼠控制与拖拽上传";
        _ctrlBar.Controls.Add(_ctrlHint);

        _btnConnect = new PillButton("连接手机", true, _ui);
        _btnConnect.Click += delegate { OpenConnectDialog(); };
        _ctrlBar.Controls.Add(_btnConnect);

        _btnBack = new PillButton("返回", false, _ui);
        _btnBack.Click += delegate { if (_hdc != null && _hdc.IsConnected) _hdc.Key("Back"); };
        _ctrlBar.Controls.Add(_btnBack);

        _btnHome = new PillButton("桌面", false, _ui);
        _btnHome.Click += delegate { if (_hdc != null && _hdc.IsConnected) _hdc.Key("Home"); };
        _ctrlBar.Controls.Add(_btnHome);

        _btnText = new PillButton("输入文字", false, _ui);
        _btnText.Click += delegate { OpenTextDialog(); };
        _ctrlBar.Controls.Add(_btnText);

        _idle.DeviceName = Environment.MachineName;
        Resize += delegate { LayoutChrome(); ResizeIsland(); };
        Load += delegate { LayoutChrome(); };
    }

    private void LayoutChrome()
    {
        int hh = S(78);
        int ch = S(46);
        int fh = S(40);
        _header.SetBounds(0, 0, ClientSize.Width, hh);
        _ctrlBar.SetBounds(0, hh, ClientSize.Width, ch);
        _footer.SetBounds(0, ClientSize.Height - fh, ClientSize.Width, fh);
        if (_videoWrap != null)
        {
            _videoWrap.SetBounds(0, hh + ch, ClientSize.Width, Math.Max(S(100), ClientSize.Height - hh - ch - fh));
        }
        _iconBox.SetBounds(S(22), (hh - S(44)) / 2, S(44), S(44));
        _titleLabel.SetBounds(S(78), S(13), S(370), S(30));
        _subLabel.SetBounds(S(79), S(43), S(430), S(22));

        int pillRight = ClientSize.Width - S(22);
        int pillH = S(34);
        if (_pill.Width <= 0) _pill.Size = new Size(S(150), pillH);
        _pill.SetBounds(pillRight - _pill.Width, (hh - _pill.Height) / 2, _pill.Width, _pill.Height);

        int qw = S(196), qh = S(30);
        _qualityBox.SetBounds(pillRight - _pill.Width - S(20) - qw, (hh - qh) / 2, qw, qh);
        _qualityLabel.SetBounds(_qualityBox.Left - S(68), (hh - S(24)) / 2, S(62), S(24));
        _subLabel.Width = Math.Max(S(160), _qualityLabel.Left - S(79) - S(10));
        _titleLabel.Width = Math.Max(S(200), _qualityLabel.Left - S(78) - S(10));
        LayoutControlBar();
    }

    private void LayoutControlBar()
    {
        if (_ctrlBar == null || _hdcPill == null) return;
        int ch = _ctrlBar.Height;
        if (ch <= 0) return;
        if (_hdcPill.Width <= 0) _hdcPill.Size = new Size(S(120), S(32));
        _hdcPill.Location = new Point(S(18), Math.Max(0, (ch - _hdcPill.Height) / 2));

        int gap = S(8);
        int right = S(18);
        int wConnect = S(90), wBack = S(56), wHome = S(56), wText = S(80);
        int total = wConnect + wBack + wHome + wText + gap * 3;
        int x = ClientSize.Width - right - total;
        int by = Math.Max(0, (ch - S(32)) / 2);
        int bh = S(32);
        _btnConnect.SetBounds(x, by, wConnect, bh); x += wConnect + gap;
        _btnBack.SetBounds(x, by, wBack, bh); x += wBack + gap;
        _btnHome.SetBounds(x, by, wHome, bh); x += wHome + gap;
        _btnText.SetBounds(x, by, wText, bh);

        int hintX = _hdcPill.Right + S(12);
        int hintW = _btnConnect.Left - S(10) - hintX;
        if (hintW < 0) hintW = 0;
        _ctrlHint.SetBounds(hintX, 0, hintW, ch);
    }

    private void PaintHeader(Graphics g)
    {
        Rectangle r = _header.ClientRectangle;
        using (SolidBrush bg = new SolidBrush(Color.FromArgb(250, 252, 255)))
            g.FillRectangle(bg, r);
        using (Pen line = new Pen(Color.FromArgb(226, 237, 248), Math.Max(1f, _ui)))
            g.DrawLine(line, 0, r.Height - 1, r.Width, r.Height - 1);
    }

    private void PaintFooter(Graphics g)
    {
        Rectangle r = _footer.ClientRectangle;
        using (SolidBrush bg = new SolidBrush(Color.FromArgb(250, 252, 255)))
            g.FillRectangle(bg, r);
        using (Pen line = new Pen(Color.FromArgb(224, 235, 247), Math.Max(1f, _ui)))
            g.DrawLine(line, 0, 0, r.Width, 0);
        using (Font f = new Font("Microsoft YaHei UI", 8.5F))
        {
            bool showNotice = _noticeText != "" && DateTime.UtcNow < _noticeUntil;
            string left = showNotice ? _noticeText : "自研 Miracast 接收 + HDC 协同控制通道 · 不依赖 Windows 自带接收器";
            Color leftColor = showNotice ? Color.FromArgb(24, 100, 160) : Color.FromArgb(112, 133, 160);
            Rectangle lr = new Rectangle(S(20), 0, r.Width - S(280), r.Height);
            TextRenderer.DrawText(g, left, f, lr, leftColor, TextFormatFlags.VerticalCenter | TextFormatFlags.Left | TextFormatFlags.EndEllipsis | TextFormatFlags.NoPadding);

            string right = FooterRightText();
            Rectangle rr = new Rectangle(r.Width - S(260), 0, S(240), r.Height);
            TextRenderer.DrawText(g, right, f, rr, Color.FromArgb(84, 107, 136), TextFormatFlags.VerticalCenter | TextFormatFlags.Right | TextFormatFlags.EndEllipsis | TextFormatFlags.NoPadding);
        }
    }

    private string FooterRightText()
    {
        if (_state == "streaming")
        {
            int vw = 0, vh = 0;
            try
            {
                if (_player != null && _player.MediaPlayer != null && _player.MediaPlayer.PlaybackSession != null)
                {
                    vw = (int)_player.MediaPlayer.PlaybackSession.NaturalVideoWidth;
                    vh = (int)_player.MediaPlayer.PlaybackSession.NaturalVideoHeight;
                }
            }
            catch { }
            string live = (vw > 0 && vh > 0) ? (" · " + vw + "×" + vh) : "";
            return _preset.ShortLabel + " · " + _preset.BitrateMbps + " Mbps" + live;
        }
        return "画质建议：" + _preset.ShortLabel + " · " + _preset.BitrateMbps + " Mbps";
    }

    protected override void OnShown(EventArgs e)
    {
        base.OnShown(e);
        LayoutChrome();
        InitXamlIsland();
        StartReceiver();
        try { NativeMethods.DragAcceptFiles(Handle, true); } catch { }
        if (_hdc != null) _hdc.Start();
        RefreshControlUi(true);
        _timer = new System.Windows.Forms.Timer();
        _timer.Interval = 800;
        _timer.Tick += delegate { OnUiTimer(); };
        _timer.Start();
        if (_previewPath != "")
        {
            try
            {
                string full = Path.GetFullPath(_previewPath);
                Uri uri = new Uri(full);
                _previewLabel = "本地预览：" + Path.GetFileName(full);
                PlaySource(MediaSource.CreateFromUri(uri), false);
            }
            catch (Exception ex)
            {
                _lastError = "预览视频加载失败：" + ex.Message;
                _state = "error";
                UpdateUi();
                WriteState();
            }
        }
    }

    private void InitXamlIsland()
    {
        try
        {
            _xamlManager = WindowsXamlManager.InitializeForCurrentThread();
            _xamlSource = new DesktopWindowXamlSource();
            IDesktopWindowXamlSourceNative native = (IDesktopWindowXamlSourceNative)_xamlSource;
            native.AttachToWindow(_videoHost.Handle);
            _islandHwnd = native.get_WindowHandle();
            NativeMethods.ShowWindow(_islandHwnd, NativeMethods.SW_HIDE);
            try
            {
                NativeMethods.DragAcceptFiles(_islandHwnd, true);
                _islandSubclass = new NativeMethods.SubclassProc(IslandWndSubclass);
                NativeMethods.SetWindowSubclass(_islandHwnd, _islandSubclass, (UIntPtr)1, IntPtr.Zero);
            }
            catch { }

            _player = new Windows.UI.Xaml.Controls.MediaPlayerElement();
            _player.AreTransportControlsEnabled = false;
            _player.Stretch = Windows.UI.Xaml.Media.Stretch.Uniform;
            _player.AutoPlay = true;
            _player.HorizontalAlignment = Windows.UI.Xaml.HorizontalAlignment.Stretch;
            _player.VerticalAlignment = Windows.UI.Xaml.VerticalAlignment.Stretch;
            _xamlRoot = new Windows.UI.Xaml.Controls.Grid();
            _xamlRoot.Background = new Windows.UI.Xaml.Media.SolidColorBrush(Windows.UI.Color.FromArgb(255, 9, 16, 30));
            _xamlRoot.Children.Add(_player);
            try
            {
                Windows.UI.Xaml.Input.PointerEventHandler pp = new Windows.UI.Xaml.Input.PointerEventHandler(OnXamlPointerPressed);
                Windows.UI.Xaml.Input.PointerEventHandler pm = new Windows.UI.Xaml.Input.PointerEventHandler(OnXamlPointerMoved);
                Windows.UI.Xaml.Input.PointerEventHandler pr = new Windows.UI.Xaml.Input.PointerEventHandler(OnXamlPointerReleased);
                Windows.UI.Xaml.Input.PointerEventHandler pc = new Windows.UI.Xaml.Input.PointerEventHandler(OnXamlPointerCanceled);
                Windows.UI.Xaml.Input.PointerEventHandler cl = new Windows.UI.Xaml.Input.PointerEventHandler(OnXamlPointerCaptureLost);
                Windows.UI.Xaml.Input.PointerEventHandler pw = new Windows.UI.Xaml.Input.PointerEventHandler(OnXamlPointerWheelChanged);
                _xamlRoot.AddHandler(Windows.UI.Xaml.UIElement.PointerPressedEvent, pp, true);
                _xamlRoot.AddHandler(Windows.UI.Xaml.UIElement.PointerMovedEvent, pm, true);
                _xamlRoot.AddHandler(Windows.UI.Xaml.UIElement.PointerReleasedEvent, pr, true);
                _xamlRoot.AddHandler(Windows.UI.Xaml.UIElement.PointerCanceledEvent, pc, true);
                _xamlRoot.AddHandler(Windows.UI.Xaml.UIElement.PointerCaptureLostEvent, cl, true);
                _xamlRoot.AddHandler(Windows.UI.Xaml.UIElement.PointerWheelChangedEvent, pw, true);
            }
            catch { }
            _xamlSource.Content = _xamlRoot;
            ResizeIsland();
        }
        catch (Exception ex)
        {
            _lastError = "初始化投屏渲染组件失败：" + ex.Message;
            _state = "error";
        }
    }

    private void StartReceiver()
    {
        if (_state == "error") { UpdateUi(); WriteState(); return; }
        try
        {
            _receiver = new MiracastReceiver();
            try
            {
                MiracastReceiverSettings def = _receiver.GetDefaultSettings();
                _friendlyName = def.FriendlyName ?? "";
            }
            catch { }
            if (_friendlyName == "" || _friendlyName.Trim() == "") _friendlyName = Environment.MachineName;
            CoreApplicationView view = CoreApplication.GetCurrentView();
            Windows.Foundation.IAsyncOperation<MiracastReceiverSession> op = _receiver.CreateSessionAsync(view);
            Stopwatch sw = Stopwatch.StartNew();
            while (op.Status == Windows.Foundation.AsyncStatus.Started)
            {
                Application.DoEvents();
                Thread.Sleep(15);
                if (sw.ElapsedMilliseconds > 8000) throw new TimeoutException("创建 Miracast 会话超时");
            }
            if (op.Status != Windows.Foundation.AsyncStatus.Completed) throw new InvalidOperationException("创建 Miracast 会话失败（" + op.Status + "）");
            _session = op.GetResults();
            if (_session == null) throw new InvalidOperationException("系统未返回 Miracast 会话");
            _session.MaxSimultaneousConnections = 1;
            _session.AllowConnectionTakeover = true;
            _session.ConnectionCreated += new Windows.Foundation.TypedEventHandler<MiracastReceiverSession, MiracastReceiverConnectionCreatedEventArgs>(OnConnectionCreated);
            _session.MediaSourceCreated += new Windows.Foundation.TypedEventHandler<MiracastReceiverSession, MiracastReceiverMediaSourceCreatedEventArgs>(OnMediaSourceCreated);
            _session.Disconnected += new Windows.Foundation.TypedEventHandler<MiracastReceiverSession, MiracastReceiverDisconnectedEventArgs>(OnDisconnected);
            var startResult = _session.Start();
            if (startResult != null && startResult.Status != MiracastReceiverSessionStartStatus.Success)
            {
                string detail = "";
                try { if (startResult.ExtendedError != null) detail = "：" + startResult.ExtendedError.Message; } catch { }
                throw new InvalidOperationException("系统接收通道启动失败（" + startResult.Status + "）" + detail);
            }
            _state = "listening";
            _lastError = "";
            UpdateUi();
            WriteState();
        }
        catch (Exception ex)
        {
            _state = "error";
            string msg = ex.Message ?? "";
            if (msg.IndexOf("receiver", StringComparison.OrdinalIgnoreCase) >= 0 || msg.IndexOf("session", StringComparison.OrdinalIgnoreCase) >= 0)
                msg = "启动投屏接收通道失败，请关闭其他正在运行的投屏接收器后重试：" + msg;
            _lastError = msg;
            UpdateUi();
            WriteState();
        }
    }

    private void OnConnectionCreated(object sender, MiracastReceiverConnectionCreatedEventArgs e)
    {
        RunOnUi(delegate
        {
            try
            {
                _connection = e.Connection;
                _device = ReadTransmitterName(_connection);
                _pin = e.Pin ?? "";
                _state = "connected";
                if (_previewPath != "") { _state = "connected"; }
                ApplyQuality(_connection);
                UpdateUi();
                WriteState();
            }
            catch (Exception ex)
            {
                _lastError = "处理投屏连接失败：" + ex.Message;
                UpdateUi();
                WriteState();
            }
        });
    }

    private void OnMediaSourceCreated(object sender, MiracastReceiverMediaSourceCreatedEventArgs e)
    {
        Windows.Foundation.Deferral deferral = null;
        try { deferral = e.GetDeferral(); } catch { }
        RunOnUi(delegate
        {
            try
            {
                if (e.Connection != null)
                {
                    _connection = e.Connection;
                    _device = ReadTransmitterName(_connection);
                }
                if (_device == "") _device = "手机设备";
                if (_connection != null) ApplyQuality(_connection);
                PlaySource(e.MediaSource, true);
            }
            catch (Exception ex)
            {
                _lastError = "投屏画面接收失败：" + ex.Message;
                _state = "error";
                UpdateUi();
                WriteState();
            }
            finally
            {
                try { if (deferral != null) deferral.Complete(); } catch { }
            }
        });
    }

    private void OnDisconnected(object sender, MiracastReceiverDisconnectedEventArgs e)
    {
        RunOnUi(delegate
        {
            StopPlayback();
            _connection = null;
            _device = "";
            _pin = "";
            _state = (_session != null) ? "listening" : "idle";
            _lastError = "";
            UpdateUi();
            WriteState();
        });
    }

    private string ReadTransmitterName(MiracastReceiverConnection c)
    {
        try
        {
            if (c != null && c.Transmitter != null)
            {
                string n = c.Transmitter.Name;
                if (n != null && n.Trim() != "") return n.Trim();
            }
        }
        catch { }
        return "手机设备";
    }

    private void ApplyQuality(MiracastReceiverConnection c)
    {
        if (c == null) return;
        MiracastReceiverStreamControl sc = null;
        MiracastReceiverVideoStreamSettings vs = null;
        try
        {
            sc = c.StreamControl;
            if (sc == null) { _suggested = false; _suggestedText = "系统未提供码率控制接口"; return; }
            vs = sc.GetVideoStreamSettings();
            if (vs == null) { _suggested = false; _suggestedText = "系统未返回当前视频流设置"; return; }
        }
        catch (Exception ex)
        {
            _suggested = false;
            _suggestedText = "读取视频流设置失败：0x" + ex.HResult.ToString("X8");
            return;
        }
        try
        {
            SizeInt32 size = new SizeInt32();
            size.Width = _preset.Width;
            size.Height = _preset.Height;
            vs.Size = size;
            vs.Bitrate = _preset.BitrateMbps * 1000000;
            sc.SuggestVideoStreamSettings(vs);
            _suggested = true;
            _suggestedW = _preset.Width;
            _suggestedH = _preset.Height;
            _suggestedMbps = _preset.BitrateMbps;
            _suggestedText = _preset.ShortLabel + " · " + _preset.BitrateMbps + " Mbps";
        }
        catch (Exception ex)
        {
            _suggested = false;
            _suggestedText = "画质建议未发送：0x" + ex.HResult.ToString("X8");
        }
    }

    // 画质建议要在关联的 MediaPlayerElement 开始播放后再发送，且首帧后稍等重试一次，
    // 否则系统接口会返回 0x8000FFFF（调用时机过早），码率/分辨率建议不会生效。
    private void ScheduleQualityApply(int delayMs)
    {
        System.Threading.Timer t = null;
        t = new System.Threading.Timer(delegate(object state)
        {
            try { if (t != null) t.Dispose(); } catch { }
            RunOnUi(delegate
            {
                if (_connection != null && _state == "streaming")
                {
                    ApplyQuality(_connection);
                    WriteState();
                }
            });
        }, null, dueTime: Math.Max(50, delayMs), period: System.Threading.Timeout.Infinite);
    }

    private void PlaySource(MediaSource source, bool fromMiracast)
    {
        if (source == null) throw new InvalidOperationException("没有可播放的投屏媒体源");
        try { if (_player.MediaPlayer != null && fromMiracast) _player.MediaPlayer.Pause(); } catch { }
        _player.Source = source;
        _player.AutoPlay = true;
        try
        {
            if (_player.MediaPlayer != null)
            {
                // 实时播放模式：关闭多余缓冲，降低投屏端到端延迟并减少卡顿。
                try { _player.MediaPlayer.RealTimePlayback = true; } catch { }
                _player.MediaPlayer.AutoPlay = true;
                if (fromMiracast)
                {
                    _player.MediaPlayer.Play();
                    ScheduleQualityApply(450);
                    ScheduleQualityApply(1800);
                    ScheduleQualityApply(3800);
                }
            }
        }
        catch { }
        if (_islandHwnd != IntPtr.Zero)
        {
            _idle.Visible = false;
            NativeMethods.ShowWindow(_islandHwnd, NativeMethods.SW_SHOW);
            ResizeIsland();
        }
        _state = "streaming";
        _lastError = "";
        UpdateUi();
        WriteState();
    }

    private void StopPlayback()
    {
        try
        {
            if (_player != null)
            {
                try { if (_player.MediaPlayer != null) _player.MediaPlayer.Pause(); } catch { }
                _player.Source = null;
            }
        }
        catch { }
        if (_islandHwnd != IntPtr.Zero)
        {
            NativeMethods.ShowWindow(_islandHwnd, NativeMethods.SW_HIDE);
        }
        _idle.Visible = true;
    }

    private void ResizeIsland()
    {
        if (_islandHwnd == IntPtr.Zero || _videoHost == null) return;
        Rectangle cr = _videoHost.ClientRectangle;
        // DesktopWindowXamlSource 的窗口是 _videoHost 的子窗口，坐标相对 _videoHost 客户区，不能再叠加一次宿主偏移
        NativeMethods.SetWindowPos(_islandHwnd, IntPtr.Zero,
            0, 0,
            Math.Max(1, cr.Width), Math.Max(1, cr.Height),
            NativeMethods.SWP_NOZORDER | NativeMethods.SWP_NOACTIVATE);
    }

    private bool CanInteract()
    {
        return _hdc != null && _hdc.IsConnected && _state == "streaming" && (_previewPath == "" || _demoHdc);
    }

    private void DemoLog(string msg)
    {
        if (!_demoHdc) return;
        try { File.AppendAllText(Path.Combine(CastPaths.RunDir, "cast_demo_cmd.log"), "[ui] " + msg + "\n", new UTF8Encoding(false)); } catch { }
    }

    private void ShowNotice(string text, int seconds)
    {
        _noticeText = text ?? "";
        _noticeUntil = DateTime.UtcNow.AddSeconds(Math.Max(1, seconds));
        try { if (_footer != null) _footer.Invalidate(); } catch { }
    }

    private void RefreshControlUi(bool layout)
    {
        if (_hdc == null || _ctrlBar == null) return;
        try
        {
            bool connected = _hdc.IsConnected;
            if (!_hdc.Available)
            {
                _hdcPill.SetState("缺少 hdc 组件", Color.FromArgb(255, 232, 235), Color.FromArgb(164, 43, 55), Color.FromArgb(229, 72, 88));
            }
            else if (_hdc.Connecting)
            {
                _hdcPill.SetState("正在连接手机…", Color.FromArgb(230, 242, 255), Color.FromArgb(30, 96, 168), Color.FromArgb(60, 140, 230));
            }
            else if (connected)
            {
                string model = _hdc.Model ?? "";
                if (model.Length > 20) model = model.Substring(0, 20);
                _hdcPill.SetState("协同已连接 · " + model, Color.FromArgb(226, 248, 235), Color.FromArgb(24, 108, 66), Color.FromArgb(34, 177, 99));
            }
            else
            {
                _hdcPill.SetState("控制未连接", Color.FromArgb(235, 240, 246), Color.FromArgb(80, 98, 120), Color.FromArgb(140, 156, 176));
            }
            _btnConnect.Text = connected ? "控制设置" : "连接手机";
            _btnConnect.Invalidate();
            _btnBack.Enabled = connected;
            _btnHome.Enabled = connected;
            _btnText.Enabled = connected;
            _ctrlHint.Text = connected
                ? "鼠标点击 / 滑动控制手机 · 拖入文件上传到手机「下载」"
                : "开启手机 USB/无线调试并连接后，可键鼠控制与拖拽上传";
            LayoutControlBar();
            _ctrlBar.Invalidate();
            if (_footer != null) _footer.Invalidate();
        }
        catch { }
    }

    private void OpenConnectDialog()
    {
        OpenConnectDialog(false);
    }

    private void OpenConnectDialog(bool autoCloseOnConnect)
    {
        if (_hdc == null) return;
        using (ConnectDialog dlg = new ConnectDialog(_hdc, autoCloseOnConnect))
        {
            dlg.ShowDialog(this);
        }
        RefreshControlUi(true);
        if (_hdc.IsConnected)
        {
            string model = _hdc.Model != "" ? _hdc.Model : "手机";
            ShowNotice("协同已连接：" + model + " · 现在可用鼠标控制手机，并可直接拖入文件上传", 8);
            WriteState();
        }
    }

    private void CheckCastActionFile()
    {
        long now = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds();
        if (now - _lastActionCheckTick < 300) return;
        _lastActionCheckTick = now;
        try
        {
            if (!File.Exists(CastPaths.ActionFile)) return;
            string action = "";
            try { action = File.ReadAllText(CastPaths.ActionFile, Encoding.UTF8).Trim(); } catch { return; }
            try { File.Delete(CastPaths.ActionFile); } catch { }
            if (action == "quick-connect") BeginQuickConnect();
            else if (action == "open-control") BeginOpenControl();
        }
        catch { }
    }

    private void BeginOpenControl()
    {
        if (_quickDialogOpen) return;
        try
        {
            if (WindowState == FormWindowState.Minimized) WindowState = FormWindowState.Normal;
            Show();
            Activate();
            BringToFront();
        }
        catch { }
        if (_hdc != null && _hdc.IsConnected)
        {
            _quickPendingSince = 0;
            ShowNotice("协同控制已连接：可用鼠标点按/滑动控制手机，并把文件拖进画面", 6);
            RefreshControlUi(true);
            WriteState();
            return;
        }
        _quickPendingSince = 0;
        _quickDialogOpen = true;
        try { OpenConnectDialog(false); }
        finally { _quickDialogOpen = false; }
        if (_hdc != null && _hdc.IsConnected)
        {
            ShowNotice("协同控制已连接：可用鼠标点按/滑动控制手机，并把文件拖进画面", 6);
            RefreshControlUi(true);
            WriteState();
        }
    }

    private void BeginQuickConnect()
    {
        if (_quickDialogOpen) return;
        try
        {
            if (WindowState == FormWindowState.Minimized) WindowState = FormWindowState.Normal;
            Show();
            Activate();
            BringToFront();
        }
        catch { }
        if (_hdc != null && _hdc.IsConnected)
        {
            _quickPendingSince = 0;
            string model = _hdc.Model != "" ? _hdc.Model : "手机";
            ShowNotice("协同已连接：" + model + " · 请用鼠标点按/滑动控制手机；把文件拖进画面即可上传", 10);
            RefreshControlUi(true);
            WriteState();
            return;
        }
        _quickPendingSince = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds();
        if (_hdc != null)
        {
            string saved = _hdc.LastAddress;
            if (!string.IsNullOrEmpty(saved)) _hdc.RequestWirelessConnect(saved);
            _hdc.RequestRefresh();
        }
        ShowNotice("已开启超级终端：正在准备协同控制，请保持手机解锁并在同一 Wi-Fi…", 8);
        RefreshControlUi(true);
        WriteState();
    }

    private void CheckQuickConnectPending()
    {
        if (_quickPendingSince <= 0 || _hdc == null) return;
        if (_hdc.IsConnected)
        {
            _quickPendingSince = 0;
            string model = _hdc.Model != "" ? _hdc.Model : "手机";
            ShowNotice("协同已连接：" + model + " · 现在可用鼠标控制手机，并可直接拖入文件上传", 8);
            RefreshControlUi(true);
            WriteState();
            return;
        }
        if (_quickDialogOpen) { _quickPendingSince = 0; return; }
        // 等待已保存的无线调试地址 / USB 自动识别（约 4 秒），仍未连上再弹出连接设置。
        if (DateTimeOffset.UtcNow.ToUnixTimeMilliseconds() - _quickPendingSince < 4200) return;
        _quickPendingSince = 0;
        _quickDialogOpen = true;
        try { OpenConnectDialog(true); }
        finally { _quickDialogOpen = false; }
    }

    private void OpenTextDialog()
    {
        if (_hdc == null || !_hdc.IsConnected)
        {
            ShowNotice("请先点「连接手机」开启协同控制", 4);
            return;
        }
        using (TextInputDialog dlg = new TextInputDialog())
        {
            if (dlg.ShowDialog(this) == DialogResult.OK)
            {
                string text = dlg.InputText;
                if (text != null && text != "")
                {
                    _hdc.InputText(text);
                    ShowNotice("已向手机当前输入框发送文字", 3);
                }
            }
        }
    }

    private bool MapToPhone(double xDip, double yDip, out int px, out int py)
    {
        px = 0; py = 0;
        if (_hdc == null || !_hdc.IsConnected || _player == null) return false;
        double aw = _player.ActualWidth;
        double ah = _player.ActualHeight;
        if (aw < 10 || ah < 10) return false;
        double vw = 0, vh = 0;
        try
        {
            if (_player.MediaPlayer != null && _player.MediaPlayer.PlaybackSession != null)
            {
                vw = _player.MediaPlayer.PlaybackSession.NaturalVideoWidth;
                vh = _player.MediaPlayer.PlaybackSession.NaturalVideoHeight;
            }
        }
        catch { }
        double contentW, contentH;
        if (vw > 0 && vh > 0)
        {
            double scale = Math.Min(aw / vw, ah / vh);
            contentW = vw * scale;
            contentH = vh * scale;
        }
        else
        {
            contentW = aw; contentH = ah;
        }
        if (contentW < 5 || contentH < 5) return false;
        double offX = (aw - contentW) / 2.0;
        double offY = (ah - contentH) / 2.0;
        double nx = (xDip - offX) / contentW;
        double ny = (yDip - offY) / contentH;
        if (nx < 0 || nx > 1 || ny < 0 || ny > 1) return false;
        int sw = _hdc.ScreenW;
        int sh = _hdc.ScreenH;
        if (sw < 100 || sh < 100) return false;
        bool videoLandscape = (vw > 0 && vh > 0) ? (vw > vh) : (aw > ah);
        bool phoneLandscape = sw > sh;
        if (videoLandscape != phoneLandscape)
        {
            int t = sw; sw = sh; sh = t;
        }
        px = (int)Math.Round(nx * (sw - 1));
        py = (int)Math.Round(ny * (sh - 1));
        if (px < 0) px = 0; if (px > sw - 1) px = sw - 1;
        if (py < 0) py = 0; if (py > sh - 1) py = sh - 1;
        return true;
    }

    private void OnXamlPointerPressed(object sender, Windows.UI.Xaml.Input.PointerRoutedEventArgs e)
    {
        try
        {
            Windows.UI.Input.PointerPoint pt = e.GetCurrentPoint(_player);
            if (_demoHdc)
            {
                try
                {
                    int dvw = 0; int dvh = 0;
                    try { dvw = (int)_player.MediaPlayer.PlaybackSession.NaturalVideoWidth; dvh = (int)_player.MediaPlayer.PlaybackSession.NaturalVideoHeight; } catch { }
                    DemoLog("down pos=" + pt.Position.X.ToString("0.0", CultureInfo.InvariantCulture) + "," + pt.Position.Y.ToString("0.0", CultureInfo.InvariantCulture) + " player=" + _player.ActualWidth.ToString("0.0", CultureInfo.InvariantCulture) + "x" + _player.ActualHeight.ToString("0.0", CultureInfo.InvariantCulture) + " video=" + dvw + "x" + dvh);
                }
                catch { }
            }
            if (pt.Properties.IsRightButtonPressed)
            {
                e.Handled = true;
                if (CanInteract()) _hdc.Key("Back");
                return;
            }
            if (!pt.Properties.IsLeftButtonPressed) return;
            if (!CanInteract())
            {
                e.Handled = true;
                if (_hdc != null && _hdc.IsConnected) return;
                ShowNotice("请先点「连接手机」开启协同控制（需打开手机 USB/无线调试）", 4);
                return;
            }
            _pointerDown = true;
            _pointerDownX = pt.Position.X;
            _pointerDownY = pt.Position.Y;
            _pointerLastX = _pointerDownX;
            _pointerLastY = _pointerDownY;
            _pointerDownTime = DateTime.UtcNow;
            try { _xamlRoot.CapturePointer(e.Pointer); } catch { }
            e.Handled = true;
        }
        catch { }
    }

    private void OnXamlPointerMoved(object sender, Windows.UI.Xaml.Input.PointerRoutedEventArgs e)
    {
        if (!_pointerDown) return;
        try
        {
            Windows.UI.Input.PointerPoint pt = e.GetCurrentPoint(_player);
            _pointerLastX = pt.Position.X;
            _pointerLastY = pt.Position.Y;
            e.Handled = true;
        }
        catch { }
    }

    private void OnXamlPointerReleased(object sender, Windows.UI.Xaml.Input.PointerRoutedEventArgs e)
    {
        if (!_pointerDown) return;
        _pointerDown = false;
        try
        {
            Windows.UI.Input.PointerPoint pt = e.GetCurrentPoint(_player);
            _pointerLastX = pt.Position.X;
            _pointerLastY = pt.Position.Y;
            try { _xamlRoot.ReleasePointerCapture(e.Pointer); } catch { }
            e.Handled = true;
            FinishVideoGesture();
        }
        catch { }
    }

    private void OnXamlPointerCanceled(object sender, Windows.UI.Xaml.Input.PointerRoutedEventArgs e)
    {
        _pointerDown = false;
    }

    private void OnXamlPointerCaptureLost(object sender, Windows.UI.Xaml.Input.PointerRoutedEventArgs e)
    {
        _pointerDown = false;
    }

    private void OnXamlPointerWheelChanged(object sender, Windows.UI.Xaml.Input.PointerRoutedEventArgs e)
    {
        try
        {
            if (!CanInteract()) return;
            int now = Environment.TickCount;
            if (unchecked(now - _lastWheelTick) < 200) { e.Handled = true; return; }
            _lastWheelTick = now;
            Windows.UI.Input.PointerPoint pt = e.GetCurrentPoint(_player);
            int delta = pt.Properties.MouseWheelDelta;
            if (delta == 0) return;
            int px, py;
            if (!MapToPhone(pt.Position.X, pt.Position.Y, out px, out py)) return;
            int sw = _hdc.ScreenW;
            int sh = _hdc.ScreenH;
            if (sw < 100 || sh < 100) return;
            bool videoLandscape = _player.ActualWidth > _player.ActualHeight;
            int vw = 0, vh = 0;
            try { vw = (int)_player.MediaPlayer.PlaybackSession.NaturalVideoWidth; vh = (int)_player.MediaPlayer.PlaybackSession.NaturalVideoHeight; } catch { }
            if (vw > 0 && vh > 0) videoLandscape = vw > vh;
            if (videoLandscape != (sw > sh)) { int t = sw; sw = sh; sh = t; }
            int step = Math.Max(S(90), sh / 5);
            if (step < 90) step = 90;
            int cx = Math.Max(step, Math.Min(sw - step, px));
            int cy = Math.Max(step, Math.Min(sh - step, py));
            int y1, y2;
            if (delta > 0) { y1 = cy - step / 2; y2 = cy + step / 2; }
            else { y1 = cy + step / 2; y2 = cy - step / 2; }
            if (y1 < 1) y1 = 1; if (y1 > sh - 2) y1 = sh - 2;
            if (y2 < 1) y2 = 1; if (y2 > sh - 2) y2 = sh - 2;
            _hdc.Swipe(cx, y1, cx, y2, 900);
            e.Handled = true;
        }
        catch { }
    }

    private void FinishVideoGesture()
    {
        if (_hdc == null || !_hdc.IsConnected) return;
        double elapsed = (DateTime.UtcNow - _pointerDownTime).TotalMilliseconds;
        double dx = _pointerLastX - _pointerDownX;
        double dy = _pointerLastY - _pointerDownY;
        double dist = Math.Sqrt(dx * dx + dy * dy);
        int x1, y1, x2, y2;
        bool ok1 = MapToPhone(_pointerDownX, _pointerDownY, out x1, out y1);
        bool ok2 = MapToPhone(_pointerLastX, _pointerLastY, out x2, out y2);
        if (!ok1 && !ok2) return;
        if (dist < 9.0)
        {
            if (!ok1) return;
            if (elapsed >= 550) _hdc.LongClick(x1, y1);
            else _hdc.Tap(x1, y1);
            return;
        }
        if (!ok1) { x1 = x2; y1 = y2; }
        if (!ok2) { x2 = x1; y2 = y1; }
        if (elapsed >= 350 && dist > 18) _hdc.Drag(x1, y1, x2, y2, 700);
        else _hdc.Swipe(x1, y1, x2, y2, 900);
    }

    private static string[] ReadDropFiles(IntPtr hDrop)
    {
        if (hDrop == IntPtr.Zero) return new string[0];
        List<string> list = new List<string>();
        try
        {
            uint count = NativeMethods.DragQueryFile(hDrop, 0xFFFFFFFF, null, 0);
            for (uint i = 0; i < count; i++)
            {
                uint len = NativeMethods.DragQueryFile(hDrop, i, null, 0);
                if (len == 0) continue;
                StringBuilder sb = new StringBuilder((int)len + 2);
                NativeMethods.DragQueryFile(hDrop, i, sb, (uint)sb.Capacity);
                string p = sb.ToString();
                if (p != "") list.Add(p);
            }
        }
        finally
        {
            try { NativeMethods.DragFinish(hDrop); } catch { }
        }
        return list.ToArray();
    }

    private IntPtr IslandWndSubclass(IntPtr hWnd, uint uMsg, IntPtr wParam, IntPtr lParam, UIntPtr uIdSubclass, IntPtr dwRefData)
    {
        if (uMsg == NativeMethods.WM_DROPFILES)
        {
            try
            {
                string[] paths = ReadDropFiles(wParam);
                if (paths.Length > 0) RunOnUi(delegate { HandleDroppedPaths(paths); });
            }
            catch { }
            return IntPtr.Zero;
        }
        return NativeMethods.DefSubclassProc(hWnd, uMsg, wParam, lParam);
    }

    protected override void WndProc(ref Message m)
    {
        if (m.Msg == (int)NativeMethods.WM_DROPFILES)
        {
            try
            {
                string[] paths = ReadDropFiles(m.WParam);
                if (paths.Length > 0) RunOnUi(delegate { HandleDroppedPaths(paths); });
            }
            catch { }
            m.Result = IntPtr.Zero;
            return;
        }
        base.WndProc(ref m);
    }

    protected override void OnDragEnter(DragEventArgs drgevent)
    {
        base.OnDragEnter(drgevent);
        try
        {
            if (drgevent.Data != null && drgevent.Data.GetDataPresent(DataFormats.FileDrop)) drgevent.Effect = DragDropEffects.Copy;
        }
        catch { }
    }

    protected override void OnDragDrop(DragEventArgs drgevent)
    {
        base.OnDragDrop(drgevent);
        try
        {
            if (drgevent.Data != null && drgevent.Data.GetDataPresent(DataFormats.FileDrop))
            {
                string[] paths = drgevent.Data.GetData(DataFormats.FileDrop) as string[];
                if (paths != null && paths.Length > 0) HandleDroppedPaths(paths);
            }
        }
        catch { }
    }

    private void HandleDroppedPaths(string[] paths)
    {
        if (paths == null || paths.Length == 0) return;
        string key = string.Join("|", paths);
        int now = Environment.TickCount;
        if (key == _lastDropKey && unchecked(now - _lastDropTick) < 900) return;
        _lastDropKey = key;
        _lastDropTick = now;
        if (_hdc == null) return;
        if (!_hdc.IsConnected)
        {
            ShowNotice("请先点「连接手机」开启协同控制，再拖入文件上传", 5);
            return;
        }
        int n = _hdc.QueueUploads(paths);
        if (n <= 0) ShowNotice("没有找到可上传的文件（空文件夹或无法读取）", 4);
        else ShowNotice("已加入上传队列：" + n + " 个文件 → 手机「下载」", 5);
    }

    private void OnUiTimer()
    {
        CheckCastActionFile();
        CheckQuickConnectPending();
        if (_state == "streaming" || _state == "connected")
        {
            UpdateUi(false);
        }
        try { if (_footer != null) _footer.Invalidate(); } catch { }
        long now = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds();
        if (now - _lastStateWriteTick >= 1000)
        {
            _lastStateWriteTick = now;
            WriteState();
        }
    }

    private void UpdateUi() { UpdateUi(true); }

    private void UpdateUi(bool layout)
    {
        try
        {
            Color fill, fore, dot;
            string text;
            if (_state == "starting") { text = "正在启动…"; fill = Color.FromArgb(230, 240, 252); fore = Color.FromArgb(63, 86, 114); dot = Color.FromArgb(96, 145, 210); }
            else if (_state == "listening") { text = "等待手机连接"; fill = Color.FromArgb(222, 246, 252); fore = Color.FromArgb(9, 105, 132); dot = Color.FromArgb(10, 174, 214); }
            else if (_state == "connected") { text = "已连接"; fill = Color.FromArgb(226, 248, 235); fore = Color.FromArgb(24, 108, 66); dot = Color.FromArgb(34, 177, 99); }
            else if (_state == "streaming") { text = "正在投屏"; fill = Color.FromArgb(220, 250, 231); fore = Color.FromArgb(18, 99, 57); dot = Color.FromArgb(24, 170, 88); }
            else if (_state == "error") { text = "接收器异常"; fill = Color.FromArgb(255, 232, 235); fore = Color.FromArgb(164, 43, 55); dot = Color.FromArgb(229, 72, 88); }
            else { text = "已停止"; fill = Color.FromArgb(235, 240, 246); fore = Color.FromArgb(80, 98, 120); dot = Color.FromArgb(140, 156, 176); }
            _pill.SetState(text, fill, fore, dot);
            if (layout) LayoutChrome();

            _idle.TitleText = _state == "error" ? "接收器未能启动" : (_state == "connected" ? "手机正在连接…" : "等待手机投屏");
            _idle.SubText = _state == "connected"
                ? "已建立系统级无线显示连接，即将开始接收画面"
                : "打开手机「无线投屏」，在设备列表中选择下方名称";
            _idle.DeviceName = _device != "" ? _device : (_friendlyName != "" ? _friendlyName : Environment.MachineName);
            _idle.PinText = _pin;
            _idle.ErrorText = _state == "error" ? (_lastError != "" ? _lastError : "未知错误，请重新启动接收器") : "";
            _idle.Starting = _state == "starting";
            _idle.Invalidate();

            _footer.Invalidate();
        }
        catch { }
    }

    private void RunOnUi(Action action)
    {
        if (IsDisposed) return;
        if (InvokeRequired)
        {
            try { BeginInvoke(action); } catch { }
        }
        else action();
    }

    private void LoadPrefs()
    {
        try
        {
            if (File.Exists(CastPaths.PrefsFile))
            {
                string key = File.ReadAllText(CastPaths.PrefsFile, Encoding.UTF8).Trim();
                foreach (QualityPreset p in _presets) if (p.Key == key) { _preset = p; break; }
            }
        }
        catch { }
    }

    private void SavePrefs()
    {
        try
        {
            Directory.CreateDirectory(CastPaths.RunDir);
            File.WriteAllText(CastPaths.PrefsFile, _preset.Key, new UTF8Encoding(false));
        }
        catch { }
    }

    private static string JsonEscape(string s)
    {
        if (s == null) return "";
        StringBuilder sb = new StringBuilder(s.Length + 8);
        foreach (char c in s)
        {
            switch (c)
            {
                case '\\': sb.Append("\\\\"); break;
                case '"': sb.Append("\\\""); break;
                case '\r': sb.Append("\\r"); break;
                case '\n': sb.Append("\\n"); break;
                case '\t': sb.Append("\\t"); break;
                default:
                    if (c < 32) sb.Append("\\u" + ((int)c).ToString("x4", CultureInfo.InvariantCulture));
                    else sb.Append(c);
                    break;
            }
        }
        return sb.ToString();
    }

    private void WriteState()
    {
        try
        {
            int vw = 0, vh = 0, pid = Process.GetCurrentProcess().Id;
            try
            {
                if (_player != null && _player.MediaPlayer != null && _player.MediaPlayer.PlaybackSession != null)
                {
                    vw = (int)_player.MediaPlayer.PlaybackSession.NaturalVideoWidth;
                    vh = (int)_player.MediaPlayer.PlaybackSession.NaturalVideoHeight;
                }
            }
            catch { }
            string pc = _friendlyName != "" ? _friendlyName : Environment.MachineName;
            StringBuilder sb = new StringBuilder();
            sb.Append("{");
            sb.Append("\"pid\":").Append(pid.ToString(CultureInfo.InvariantCulture));
            sb.Append(",\"state\":\"").Append(JsonEscape(_state)).Append("\"");
            sb.Append(",\"pcName\":\"").Append(JsonEscape(pc)).Append("\"");
            sb.Append(",\"friendlyName\":\"").Append(JsonEscape(pc)).Append("\"");
            sb.Append(",\"device\":\"").Append(JsonEscape(_device)).Append("\"");
            sb.Append(",\"pin\":\"").Append(JsonEscape(_pin)).Append("\"");
            sb.Append(",\"quality\":\"").Append(JsonEscape(_preset.Key)).Append("\"");
            sb.Append(",\"qualityLabel\":\"").Append(JsonEscape(_preset.ShortLabel)).Append("\"");
            sb.Append(",\"suggested\":").Append(_suggested ? "true" : "false");
            sb.Append(",\"suggestedW\":").Append(_suggestedW.ToString(CultureInfo.InvariantCulture));
            sb.Append(",\"suggestedH\":").Append(_suggestedH.ToString(CultureInfo.InvariantCulture));
            sb.Append(",\"suggestedMbps\":").Append(_suggestedMbps.ToString(CultureInfo.InvariantCulture));
            sb.Append(",\"suggestedText\":\"").Append(JsonEscape(_suggestedText)).Append("\"");
            sb.Append(",\"preview\":\"").Append(JsonEscape(_previewLabel)).Append("\"");
            sb.Append(",\"videoW\":").Append(vw.ToString(CultureInfo.InvariantCulture));
            sb.Append(",\"videoH\":").Append(vh.ToString(CultureInfo.InvariantCulture));
            bool ctrlAvail = _hdc != null && _hdc.Available;
            bool ctrlConn = _hdc != null && _hdc.IsConnected;
            sb.Append(",\"controlAvailable\":").Append(ctrlAvail ? "true" : "false");
            sb.Append(",\"controlConnected\":").Append(ctrlConn ? "true" : "false");
            sb.Append(",\"controlTarget\":\"").Append(JsonEscape(_hdc != null ? _hdc.Target : "")).Append("\"");
            sb.Append(",\"controlModel\":\"").Append(JsonEscape(_hdc != null ? _hdc.Model : "")).Append("\"");
            sb.Append(",\"controlW\":").Append((_hdc != null ? _hdc.ScreenW : 0).ToString(CultureInfo.InvariantCulture));
            sb.Append(",\"controlH\":").Append((_hdc != null ? _hdc.ScreenH : 0).ToString(CultureInfo.InvariantCulture));
            sb.Append(",\"error\":\"").Append(JsonEscape(_lastError)).Append("\"");
            sb.Append(",\"updated\":").Append(DateTimeOffset.UtcNow.ToUnixTimeSeconds().ToString(CultureInfo.InvariantCulture));
            sb.Append("}");
            Directory.CreateDirectory(CastPaths.RunDir);
            string tmp = CastPaths.StateFile + ".tmp";
            File.WriteAllText(tmp, sb.ToString(), new UTF8Encoding(false));
            if (File.Exists(CastPaths.StateFile)) File.Delete(CastPaths.StateFile);
            File.Move(tmp, CastPaths.StateFile);
        }
        catch { }
    }

    protected override void OnFormClosing(FormClosingEventArgs e)
    {
        try { if (_timer != null) _timer.Stop(); } catch { }
        try
        {
            if (_session != null)
            {
                try { _session.ConnectionCreated -= new Windows.Foundation.TypedEventHandler<MiracastReceiverSession, MiracastReceiverConnectionCreatedEventArgs>(OnConnectionCreated); } catch { }
                try { _session.MediaSourceCreated -= new Windows.Foundation.TypedEventHandler<MiracastReceiverSession, MiracastReceiverMediaSourceCreatedEventArgs>(OnMediaSourceCreated); } catch { }
                try { _session.Disconnected -= new Windows.Foundation.TypedEventHandler<MiracastReceiverSession, MiracastReceiverDisconnectedEventArgs>(OnDisconnected); } catch { }
                try { _session.Dispose(); } catch { }
            }
        }
        catch { }
        try
        {
            if (_player != null)
            {
                try { if (_player.MediaPlayer != null) _player.MediaPlayer.Pause(); } catch { }
                _player.Source = null;
            }
        }
        catch { }
        try { if (_xamlSource != null) _xamlSource.Dispose(); } catch { }
        try { if (_hdc != null) _hdc.Dispose(); } catch { }
        try { if (_islandHwnd != IntPtr.Zero && _islandSubclass != null) NativeMethods.RemoveWindowSubclass(_islandHwnd, _islandSubclass, (UIntPtr)1); } catch { }
        _state = "stopped";
        WriteState();
        base.OnFormClosing(e);
    }
}

internal sealed class ChromePanel : Panel
{
    public ChromePanel(Form owner, bool header)
    {
        DoubleBuffered = true;
        ResizeRedraw = true;
        BackColor = header ? Color.FromArgb(250, 252, 255) : Color.FromArgb(250, 252, 255);
    }
}

internal static class Program
{
    private static Mutex _mutex;

    [STAThread]
    private static void Main(string[] args)
    {
        string preview = "";
        bool demoHdc = false;
        for (int i = 0; i < args.Length; i++)
        {
            if (args[i] == "--preview" && i + 1 < args.Length) { preview = args[i + 1]; i++; }
            else if (args[i].StartsWith("--preview=", StringComparison.Ordinal)) preview = args[i].Substring("--preview=".Length);
            else if (args[i] == "--demo-hdc") demoHdc = true;
        }
        bool createdNew = false;
        try
        {
            _mutex = new Mutex(true, "Local\\LumferryCastReceiverV1", out createdNew);
        }
        catch { createdNew = true; }
        if (!createdNew)
        {
            IntPtr hwnd = NativeMethods.FindWindow(null, CastForm.WindowTitle);
            if (hwnd != IntPtr.Zero)
            {
                NativeMethods.ShowWindow(hwnd, NativeMethods.SW_RESTORE);
                NativeMethods.SetForegroundWindow(hwnd);
            }
            return;
        }
        try { NativeMethods.SetProcessDPIAware(); } catch { }
        Application.EnableVisualStyles();
        Application.SetCompatibleTextRenderingDefault(false);
        try
        {
            Application.Run(new CastForm(preview, demoHdc));
        }
        catch (Exception ex)
        {
            try
            {
                Directory.CreateDirectory(CastPaths.RunDir);
                string json = "{\"pid\":" + Process.GetCurrentProcess().Id + ",\"state\":\"error\",\"error\":\"" + JsonEsc(ex.Message) + "\",\"updated\":" + DateTimeOffset.UtcNow.ToUnixTimeSeconds() + "}";
                File.WriteAllText(CastPaths.StateFile, json, new UTF8Encoding(false));
            }
            catch { }
        }
        finally
        {
            try { if (_mutex != null) { _mutex.ReleaseMutex(); _mutex.Dispose(); } } catch { }
        }
    }

    private static string JsonEsc(string s)
    {
        if (s == null) return "";
        return s.Replace("\\", "\\\\").Replace("\"", "\\\"").Replace("\r", " ").Replace("\n", " ");
    }
}