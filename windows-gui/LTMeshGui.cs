using System;
using System.Collections.Generic;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Diagnostics;
using System.IO;
using System.Net;
using System.Text;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Forms;

namespace LTMeshGui
{
    static class Theme
    {
        public static readonly Color Background = Color.FromArgb(8, 13, 26);
        public static readonly Color Sidebar = Color.FromArgb(15, 23, 42);
        public static readonly Color Card = Color.FromArgb(17, 24, 39);
        public static readonly Color CardAlt = Color.FromArgb(23, 32, 51);
        public static readonly Color Text = Color.FromArgb(236, 242, 255);
        public static readonly Color Muted = Color.FromArgb(148, 163, 184);
        public static readonly Color Accent = Color.FromArgb(59, 130, 246);
        public static readonly Color Green = Color.FromArgb(34, 197, 94);
        public static readonly Color Red = Color.FromArgb(239, 68, 68);
        public static readonly Color Border = Color.FromArgb(41, 55, 78);
    }

    sealed class RoundPanel : Panel
    {
        public int Radius = 16;
        public Color Border = Theme.Border;
        public RoundPanel()
        {
            SetStyle(ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer | ControlStyles.UserPaint | ControlStyles.ResizeRedraw, true);
        }
        protected override void OnPaint(PaintEventArgs e)
        {
            e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
            Rectangle rect = new Rectangle(0, 0, Width - 1, Height - 1);
            using (GraphicsPath path = Rounded(rect, Radius))
            using (SolidBrush brush = new SolidBrush(BackColor))
            using (Pen pen = new Pen(Border))
            {
                e.Graphics.FillPath(brush, path);
                e.Graphics.DrawPath(pen, path);
            }
        }
        public static GraphicsPath Rounded(Rectangle rect, int radius)
        {
            int d = radius * 2;
            GraphicsPath path = new GraphicsPath();
            path.AddArc(rect.X, rect.Y, d, d, 180, 90);
            path.AddArc(rect.Right - d, rect.Y, d, d, 270, 90);
            path.AddArc(rect.Right - d, rect.Bottom - d, d, d, 0, 90);
            path.AddArc(rect.X, rect.Bottom - d, d, d, 90, 90);
            path.CloseFigure();
            return path;
        }
    }

    sealed class RoundButton : Button
    {
        public int Radius = 9;
        public Color HoverBack = Theme.CardAlt;
        private bool hover;
        public RoundButton()
        {
            SetStyle(ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer | ControlStyles.UserPaint | ControlStyles.ResizeRedraw, true);
            FlatStyle = FlatStyle.Flat;
            FlatAppearance.BorderSize = 0;
            Cursor = Cursors.Hand;
        }
        protected override void OnMouseEnter(EventArgs e) { hover = true; Invalidate(); base.OnMouseEnter(e); }
        protected override void OnMouseLeave(EventArgs e) { hover = false; Invalidate(); base.OnMouseLeave(e); }
        protected override void OnPaint(PaintEventArgs e)
        {
            e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
            Color back = Enabled ? (hover ? HoverBack : BackColor) : Color.FromArgb(45, 55, 72);
            Rectangle rect = new Rectangle(0, 0, Width - 1, Height - 1);
            using (GraphicsPath path = RoundPanel.Rounded(rect, Radius))
            using (SolidBrush brush = new SolidBrush(back))
                e.Graphics.FillPath(brush, path);
            TextFormatFlags flags = TextFormatFlags.VerticalCenter | TextFormatFlags.EndEllipsis;
            if (TextAlign == ContentAlignment.MiddleLeft) flags |= TextFormatFlags.Left;
            else flags |= TextFormatFlags.HorizontalCenter;
            Rectangle textRect = new Rectangle(Padding.Left + 8, 0, Width - Padding.Left - 8, Height);
            TextRenderer.DrawText(e.Graphics, Text, Font, textRect, Enabled ? ForeColor : Theme.Muted, flags);
        }
    }

    sealed class Instance
    {
        public string Name;
        public string Port;
        public string TokenPath;
        public string ConfigPath;
        public string StateDir;
        public override string ToString() { return Name + "  ·  " + Port; }
    }

    sealed class ApiException : Exception
    {
        public ApiException(string message) : base(message) { }
    }

    sealed class ApiClient
    {
        private readonly string baseUrl;
        private readonly string token;
        private readonly JavaScriptSerializer serializer = new JavaScriptSerializer();
        public ApiClient(string port, string tokenPath)
        {
            baseUrl = "http://127.0.0.1:" + port;
            token = File.ReadAllText(tokenPath).Trim();
        }
        public Dictionary<string, object> Get(string path) { return Request("GET", path, null, false); }
        public Dictionary<string, object> Post(string path, bool confirm)
        {
            return Request("POST", path, "{}", confirm);
        }
        private Dictionary<string, object> Request(string method, string path, string body, bool confirm)
        {
            HttpWebRequest request = (HttpWebRequest)WebRequest.Create(baseUrl + path);
            request.Method = method;
            request.Timeout = 10000;
            request.ReadWriteTimeout = 10000;
            request.Accept = "application/json";
            request.Headers["Authorization"] = "Bearer " + token;
            if (method != "GET")
            {
                request.Headers["X-LTmesh-CSRF"] = "1";
                if (confirm) request.Headers["X-LTmesh-Confirm"] = "true";
                request.ContentType = "application/json";
                byte[] payload = Encoding.UTF8.GetBytes(body ?? "{}");
                request.ContentLength = payload.Length;
                using (Stream stream = request.GetRequestStream()) stream.Write(payload, 0, payload.Length);
            }
            try
            {
                using (HttpWebResponse response = (HttpWebResponse)request.GetResponse())
                using (StreamReader reader = new StreamReader(response.GetResponseStream(), Encoding.UTF8))
                {
                    string text = reader.ReadToEnd();
                    if (String.IsNullOrEmpty(text)) return new Dictionary<string, object>();
                    return serializer.DeserializeObject(text) as Dictionary<string, object> ?? new Dictionary<string, object>();
                }
            }
            catch (WebException error)
            {
                HttpWebResponse response = error.Response as HttpWebResponse;
                string message = error.Message;
                if (response != null)
                {
                    using (StreamReader reader = new StreamReader(response.GetResponseStream(), Encoding.UTF8))
                    {
                        string text = reader.ReadToEnd();
                        try
                        {
                            Dictionary<string, object> parsed = serializer.DeserializeObject(text) as Dictionary<string, object>;
                            if (parsed != null && parsed.ContainsKey("error")) message = Convert.ToString(parsed["error"]);
                        }
                        catch { }
                    }
                    message = "HTTP " + (int)response.StatusCode + ": " + message;
                }
                throw new ApiException(message);
            }
        }
    }

    sealed class AddNetworkDialog : Form
    {
        public string NetworkName = "";
        public string Server = "";
        public Dictionary<string, object> Profile;
        private TextBox nameBox, codeBox, serverBox;
        private Label errorLabel;
        public AddNetworkDialog()
        {
            Text = "添加网络";
            Width = 460; Height = 360;
            StartPosition = FormStartPosition.CenterParent;
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MaximizeBox = false; MinimizeBox = false;
            BackColor = Theme.Background; ForeColor = Theme.Text;
            Font = new Font("Segoe UI", 10f);
            Label title = new Label { Text = "数字码添加网络", Font = new Font("Segoe UI", 16f, FontStyle.Bold), ForeColor = Theme.Text, AutoSize = true, Location = new Point(24, 20) };
            Controls.Add(title);
            Controls.Add(new Label { Text = "网络名称", ForeColor = Theme.Muted, AutoSize = true, Location = new Point(24, 78) });
            nameBox = new TextBox { Location = new Point(24, 102), Width = 390, BackColor = Theme.Card, ForeColor = Theme.Text, BorderStyle = BorderStyle.FixedSingle };
            nameBox.Text = "net2"; Controls.Add(nameBox);
            Controls.Add(new Label { Text = "10 位数字加入码", ForeColor = Theme.Muted, AutoSize = true, Location = new Point(24, 138) });
            codeBox = new TextBox { Location = new Point(24, 162), Width = 390, BackColor = Theme.Card, ForeColor = Theme.Text, BorderStyle = BorderStyle.FixedSingle };
            Controls.Add(codeBox);
            Controls.Add(new Label { Text = "控制面服务器", ForeColor = Theme.Muted, AutoSize = true, Location = new Point(24, 198) });
            serverBox = new TextBox { Location = new Point(24, 222), Width = 390, BackColor = Theme.Card, ForeColor = Theme.Text, BorderStyle = BorderStyle.FixedSingle };
            serverBox.Text = "https://control.lt12138.top"; Controls.Add(serverBox);
            errorLabel = new Label { Text = "", ForeColor = Theme.Red, AutoSize = true, Location = new Point(24, 258) };
            Controls.Add(errorLabel);
            RoundButton add = new RoundButton { Text = "添加并连接", Location = new Point(24, 286), Width = 160, Height = 38, BackColor = Theme.Accent, ForeColor = Color.White, Font = new Font("Segoe UI", 10f, FontStyle.Bold) };
            add.Click += delegate { Fetch(); };
            Controls.Add(add);
            RoundButton cancel = new RoundButton { Text = "取消", Location = new Point(200, 286), Width = 110, Height = 38, BackColor = Theme.CardAlt, ForeColor = Theme.Text };
            cancel.Click += delegate { DialogResult = DialogResult.Cancel; Close(); };
            Controls.Add(cancel);
        }
        private void Fetch()
        {
            string name = nameBox.Text.Trim();
            string code = codeBox.Text.Trim();
            string server = serverBox.Text.Trim();
            errorLabel.Text = "";
            if (!System.Text.RegularExpressions.Regex.IsMatch(name, "^[A-Za-z0-9_-]+$")) { errorLabel.Text = "网络名称只能包含字母、数字、下划线和短横线"; return; }
            if (!System.Text.RegularExpressions.Regex.IsMatch(code, "^\\d{10}$")) { errorLabel.Text = "请输入 10 位数字加入码"; return; }
            if (server == "") server = "https://control.lt12138.top";
            if (!server.StartsWith("http://") && !server.StartsWith("https://")) server = "https://" + server;
            while (server.EndsWith("/")) server = server.Substring(0, server.Length - 1);
            try
            {
                HttpWebRequest request = (HttpWebRequest)WebRequest.Create(server + "/api/join-codes/" + code);
                request.Method = "GET";
                request.Timeout = 12000;
                request.Accept = "application/json";
                using (HttpWebResponse response = (HttpWebResponse)request.GetResponse())
                using (StreamReader reader = new StreamReader(response.GetResponseStream(), Encoding.UTF8))
                {
                    string text = reader.ReadToEnd();
                    JavaScriptSerializer serializer = new JavaScriptSerializer();
                    Profile = serializer.DeserializeObject(text) as Dictionary<string, object>;
                    if (Profile == null) throw new Exception("JSON profile missing");
                }
                NetworkName = name;
                Server = server;
                DialogResult = DialogResult.OK;
                Close();
            }
            catch (Exception error)
            {
                errorLabel.Text = "数字码查询失败：" + error.Message;
            }
        }
    }

    sealed class MainForm : Form
    {
        private readonly List<Instance> instances = new List<Instance>();
        private ComboBox instanceCombo;
        private Panel content;
        private Label badge;
        private readonly Dictionary<string, Panel> pages = new Dictionary<string, Panel>();
        private readonly Dictionary<string, Button> nav = new Dictionary<string, Button>();
        private string page = "overview";
        private Label coreLabel, controlLabel, vipLabel, peersLabel, overviewServicesLabel, servicesLabel, networkInfoLabel, settingsInfoLabel;
        private RichTextBox logsBox;
        private Button startButton, stopButton, restartButton, refreshButton, logsButton;
        private bool busy;

        public MainForm()
        {
            Text = "LTMesh";
            Width = 1200; Height = 780; MinimumSize = new Size(1040, 680);
            StartPosition = FormStartPosition.CenterScreen;
            BackColor = Theme.Background;
            ForeColor = Theme.Text;
            Font = new Font("Segoe UI", 10f);
            LoadInstances();
            BuildUi();
            RefreshStatus();
        }

        private void LoadInstances()
        {
            instances.Clear();
            string programData = Environment.GetFolderPath(Environment.SpecialFolder.CommonApplicationData);
            string primary = Path.Combine(programData, "ltmesh");
            instances.Add(new Instance {
                Name = "主网络",
                Port = "7781",
                TokenPath = Path.Combine(primary, "state", "management.token"),
                ConfigPath = Path.Combine(primary, "config.json"),
                StateDir = Path.Combine(primary, "state")
            });
            string networks = Path.Combine(primary, "networks");
            if (Directory.Exists(networks))
            {
                foreach (string directory in Directory.GetDirectories(networks))
                {
                    string name = Path.GetFileName(directory);
                    string portFile = Path.Combine(directory, name + ".port");
                    if (!File.Exists(portFile)) continue;
                    instances.Add(new Instance {
                        Name = name,
                        Port = File.ReadAllText(portFile).Trim(),
                        TokenPath = Path.Combine(primary, "networks-state", name, "management.token"),
                        ConfigPath = Path.Combine(directory, name + ".json"),
                        StateDir = Path.Combine(primary, "networks-state", name)
                    });
                }
            }
        }

        private void BuildUi()
        {
            Panel sidebar = new Panel { Dock = DockStyle.Left, Width = 230, BackColor = Theme.Sidebar };
            Label brand = new Label { Text = "LTMesh", Font = new Font("Segoe UI", 22f, FontStyle.Bold), ForeColor = Theme.Text, AutoSize = true, Location = new Point(28, 28) };
            Label sub = new Label { Text = "P2P 组网客户端", Font = new Font("Segoe UI", 9f), ForeColor = Theme.Muted, AutoSize = true, Location = new Point(30, 72) };
            sidebar.Controls.Add(brand); sidebar.Controls.Add(sub);
            AddNav(sidebar, "overview", "◉  总览", 120);
            AddNav(sidebar, "networks", "▣  网络", 174);
            AddNav(sidebar, "services", "✦  服务", 228);
            AddNav(sidebar, "logs", "▤  日志", 282);
            AddNav(sidebar, "settings", "⚙  设置", 336);
            Label footer = new Label { Text = "本地管理 API · 127.0.0.1", ForeColor = Theme.Muted, AutoSize = true, Location = new Point(28, 720) };
            sidebar.Controls.Add(footer);
            Controls.Add(sidebar);

            Panel header = new Panel { Dock = DockStyle.Top, Height = 80, BackColor = Theme.Background, Padding = new Padding(18, 14, 18, 8) };
            instanceCombo = new ComboBox { DropDownStyle = ComboBoxStyle.DropDownList, Width = 240, BackColor = Theme.Card, ForeColor = Theme.Text, FlatStyle = FlatStyle.Flat };
            foreach (Instance item in instances) instanceCombo.Items.Add(item);
            instanceCombo.SelectedIndex = 0;
            instanceCombo.SelectedIndexChanged += delegate { RefreshStatus(); };
            badge = new Label { Text = "● 未连接", ForeColor = Theme.Muted, AutoSize = true, Font = new Font("Segoe UI", 10f, FontStyle.Bold) };
            refreshButton = MakeButton("刷新", Theme.CardAlt, Theme.Text, 80);
            refreshButton.Location = new Point(900, 22);
            refreshButton.Click += delegate { RefreshStatus(); };
            header.Controls.Add(instanceCombo); header.Controls.Add(badge); header.Controls.Add(refreshButton);
            instanceCombo.Location = new Point(250, 22);
            badge.Location = new Point(520, 28);
            Controls.Add(header);

            content = new Panel { Dock = DockStyle.Fill, BackColor = Theme.Background, Padding = new Padding(24, 18, 24, 24) };
            Controls.Add(content);
            content.BringToFront();

            Panel overview = NewPage("overview");
            RoundPanel card = NewCard(20, 62, 880, 340);
            overview.Controls.Add(card);
            Label title = LabelAt("总览", 24, 18, 18f, FontStyle.Bold);
            overview.Controls.Add(title);
            card.Controls.Add(LabelAt("核心", 24, 24, 10f, FontStyle.Regular, Theme.Muted));
            coreLabel = LabelAt("—", 150, 24);
            card.Controls.Add(coreLabel);
            card.Controls.Add(LabelAt("控制面", 24, 66, 10f, FontStyle.Regular, Theme.Muted));
            controlLabel = LabelAt("—", 150, 66);
            card.Controls.Add(controlLabel);
            card.Controls.Add(LabelAt("虚拟 IP", 24, 108, 10f, FontStyle.Regular, Theme.Muted));
            vipLabel = LabelAt("—", 150, 108);
            card.Controls.Add(vipLabel);
            card.Controls.Add(LabelAt("对端", 24, 150, 10f, FontStyle.Regular, Theme.Muted));
            peersLabel = LabelAt("—", 150, 150);
            peersLabel.MaximumSize = new Size(620, 0);
            card.Controls.Add(peersLabel);
            card.Controls.Add(LabelAt("服务", 24, 192, 10f, FontStyle.Regular, Theme.Muted));
            overviewServicesLabel = LabelAt("—", 150, 192);
            overviewServicesLabel.MaximumSize = new Size(620, 0);
            card.Controls.Add(overviewServicesLabel);
            startButton = MakeButton("连接", Theme.Green, Color.Black, 110);
            startButton.Location = new Point(150, 282); startButton.Click += delegate { CoreAction("start"); };
            stopButton = MakeButton("断开", Theme.Red, Color.White, 110);
            stopButton.Location = new Point(272, 282); stopButton.Click += delegate { CoreAction("stop"); };
            restartButton = MakeButton("重启", Theme.CardAlt, Theme.Text, 110);
            restartButton.Location = new Point(394, 282); restartButton.Click += delegate { CoreAction("restart"); };
            card.Controls.Add(startButton); card.Controls.Add(stopButton); card.Controls.Add(restartButton);

            Panel networks = NewPage("networks");
            networks.Controls.Add(LabelAt("网络实例", 24, 18, 18f, FontStyle.Bold));
            Label netNote = LabelAt("同一台 Windows 可运行多个独立网络实例；每个实例使用不同 TUN、身份和管理端口。", 24, 58, 9.5f, FontStyle.Regular, Theme.Muted);
            networks.Controls.Add(netNote);
            RoundButton addButton = (RoundButton)MakeButton("＋ 添加网络", Theme.Accent, Color.White, 160);
            addButton.Location = new Point(24, 90);
            addButton.Click += delegate { AddNetwork(); };
            networks.Controls.Add(addButton);
            networkInfoLabel = LabelAt("", 24, 146);
            networkInfoLabel.MaximumSize = new Size(820, 0);
            networks.Controls.Add(networkInfoLabel);

            Panel services = NewPage("services");
            services.Controls.Add(LabelAt("服务", 24, 18, 18f, FontStyle.Bold));
            Label serviceNote = LabelAt("默认组网内授权 peer 可访问本机所有 TCP/UDP 端口；设置 allow_all_services=false 可恢复服务白名单。", 24, 58, 9.5f, FontStyle.Regular, Theme.Muted);
            serviceNote.MaximumSize = new Size(820, 0);
            servicesLabel = LabelAt("", 24, 110);
            servicesLabel.MaximumSize = new Size(820, 0);
            services.Controls.Add(serviceNote); services.Controls.Add(servicesLabel);

            Panel logs = NewPage("logs");
            logs.Controls.Add(LabelAt("日志", 24, 18, 18f, FontStyle.Bold));
            logsButton = MakeButton("刷新日志", Theme.CardAlt, Theme.Text, 110);
            logsButton.Location = new Point(24, 58); logsButton.Click += delegate { RefreshLogs(); };
            logs.Controls.Add(logsButton);
            logsBox = new RichTextBox { Location = new Point(24, 100), Size = new Size(820, 460), BackColor = Theme.Card, ForeColor = Theme.Text, BorderStyle = BorderStyle.None, Font = new Font("Consolas", 9.5f), ReadOnly = true, Anchor = AnchorStyles.Top | AnchorStyles.Left | AnchorStyles.Right | AnchorStyles.Bottom };
            logs.Controls.Add(logsBox);

            Panel settings = NewPage("settings");
            settings.Controls.Add(LabelAt("设置", 24, 18, 18f, FontStyle.Bold));
            settingsInfoLabel = LabelAt("", 24, 62);
            settingsInfoLabel.MaximumSize = new Size(820, 0);
            settings.Controls.Add(settingsInfoLabel);

            content.Controls.Add(overview); content.Controls.Add(networks); content.Controls.Add(services); content.Controls.Add(logs); content.Controls.Add(settings);
            ShowPage("overview");
        }

        private Panel NewPage(string name)
        {
            Panel panel = new Panel { Dock = DockStyle.Fill, BackColor = Theme.Background, Visible = false };
            pages[name] = panel;
            return panel;
        }

        private RoundPanel NewCard(int x, int y, int w, int h)
        {
            return new RoundPanel { Location = new Point(x, y), Size = new Size(w, h), BackColor = Theme.Card, Padding = new Padding(20), Border = Theme.Border };
        }

        private Label LabelAt(string text, int x, int y, float size = 10f, FontStyle style = FontStyle.Regular, Color? color = null)
        {
            Label label = new Label { Text = text, Location = new Point(x, y), AutoSize = true, Font = new Font("Segoe UI", size, style), ForeColor = color ?? Theme.Text };
            return label;
        }

        private Button MakeButton(string text, Color back, Color fore, int width)
        {
            RoundButton button = new RoundButton { Text = text, Width = width, Height = 38, BackColor = back, ForeColor = fore, Font = new Font("Segoe UI", 9.5f, FontStyle.Bold), HoverBack = ControlPaint.Light(back, 0.15f) };
            return button;
        }

        private void AddNav(Panel sidebar, string key, string text, int y)
        {
            RoundButton button = new RoundButton { Text = text, Location = new Point(14, y), Width = 202, Height = 44, BackColor = Theme.Sidebar, ForeColor = Theme.Muted, TextAlign = ContentAlignment.MiddleLeft, Padding = new Padding(18, 0, 0, 0), Font = new Font("Segoe UI", 10.5f), Radius = 10, HoverBack = Theme.Card };
            button.Click += delegate { ShowPage(key); };
            sidebar.Controls.Add(button);
            nav[key] = button;
        }

        private void ShowPage(string key)
        {
            page = key;
            foreach (KeyValuePair<string, Panel> item in pages) item.Value.Visible = item.Key == key;
            foreach (KeyValuePair<string, Button> item in nav)
            {
                item.Value.BackColor = item.Key == key ? Theme.CardAlt : Theme.Sidebar;
                item.Value.ForeColor = item.Key == key ? Theme.Text : Theme.Muted;
                item.Value.Font = new Font("Segoe UI", 11f, item.Key == key ? FontStyle.Bold : FontStyle.Regular);
            }
            if (key == "logs") RefreshLogs();
            if (key == "networks") RefreshInstanceInfo();
            if (key == "settings") RefreshSettings();
        }

        private Instance SelectedInstance()
        {
            return instanceCombo.SelectedItem as Instance ?? (instances.Count > 0 ? instances[0] : null);
        }

        private void ReloadInstanceCombo(string selectName)
        {
            LoadInstances();
            instanceCombo.Items.Clear();
            foreach (Instance item in instances) instanceCombo.Items.Add(item);
            int selected = 0;
            for (int i = 0; i < instances.Count; i++)
            {
                if (instances[i].Name == selectName) { selected = i; break; }
            }
            instanceCombo.SelectedIndex = selected;
        }

        private void AddNetwork()
        {
            using (AddNetworkDialog dialog = new AddNetworkDialog())
            {
                if (dialog.ShowDialog(this) != DialogResult.OK) return;
                Dictionary<string, object> profile = dialog.Profile;
                string name = dialog.NetworkName;
                string control = Str(profile, "control");
                string controlKey = Str(profile, "control_key");
                string network = Str(profile, "network");
                string invite = Str(profile, "invite");
                if (control == "" || controlKey == "" || network == "" || invite == "")
                {
                    ShowError("数字码返回的加入信息不完整");
                    return;
                }
                string tun = "ltmesh" + instances.Count;
                JavaScriptSerializer serializer = new JavaScriptSerializer();
                Dictionary<string, object> config = new Dictionary<string, object>();
                config["name"] = "windows-" + network;
                config["tun"] = tun;
                config["mtu"] = 1200;
                config["udp_listen"] = "0.0.0.0:0";
                config["control"] = control;
                config["control_key"] = controlKey;
                config["network"] = network;
                config["invite"] = invite;
                config["allow_all_services"] = true;
                string relay = Str(profile, "relay");
                string relayKey = Str(profile, "relay_key");
                string rendezvous = Str(profile, "rendezvous");
                string serverKey = Str(profile, "server_key");
                if (relay != "") { config["relay"] = relay; config["relay_key"] = relayKey; }
                if (rendezvous != "") { config["rendezvous"] = rendezvous; config["server_key"] = serverKey; }
                string temp = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.CommonApplicationData), "ltmesh", "new-network-" + Guid.NewGuid().ToString("N") + ".json");
                string programData = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.CommonApplicationData), "ltmesh");
                string script = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles), "ltmesh", "ltmesh-networks.ps1");
                string wintun = Path.Combine(programData, "wintun.dll");
                try
                {
                    Directory.CreateDirectory(programData);
                    File.WriteAllText(temp, serializer.Serialize(config), new UTF8Encoding(false));
                    if (!File.Exists(script)) throw new Exception("找不到 ltmesh-networks.ps1");
                    ProcessStartInfo info = new ProcessStartInfo("powershell.exe", "-NoProfile -ExecutionPolicy Bypass -File \"" + script + "\" add \"" + name + "\" \"" + temp + "\" -WintunDll \"" + wintun + "\" -StartNow");
                    info.UseShellExecute = false;
                    info.CreateNoWindow = true;
                    info.RedirectStandardOutput = true;
                    info.RedirectStandardError = true;
                    using (Process process = Process.Start(info))
                    {
                        string output = process.StandardOutput.ReadToEnd() + process.StandardError.ReadToEnd();
                        process.WaitForExit(90000);
                        if (process.ExitCode != 0) throw new Exception("添加网络失败：\r\n" + output);
                    }
                    ReloadInstanceCombo(name);
                    ShowPage("networks");
                    RefreshStatus();
                }
                catch (Exception error)
                {
                    ShowError(error.Message);
                }
                finally
                {
                    try { File.Delete(temp); } catch { }
                }
            }
        }

        private void RefreshInstanceInfo()
        {
            StringBuilder text = new StringBuilder();
            foreach (Instance item in instances)
            {
                text.AppendLine(item.Name + "    管理端口 " + item.Port + "    配置 " + item.ConfigPath);
            }
            if (networkInfoLabel != null) networkInfoLabel.Text = text.ToString();
        }

        private void RefreshSettings()
        {
            Instance item = SelectedInstance();
            if (item == null) return;
            settingsInfoLabel.Text = "管理 API：http://127.0.0.1:" + item.Port + "/\r\n\r\n管理 token 文件：" + item.TokenPath + "\r\n\r\n配置文件：" + item.ConfigPath + "\r\n\r\n状态目录：" + item.StateDir + "\r\n\r\nWintun DLL：C:\\ProgramData\\ltmesh\\wintun.dll\r\n\r\n本界面直接调用本机管理 API，不加载网页。";
        }

        private void RefreshStatus()
        {
            Instance item = SelectedInstance();
            if (item == null || busy) return;
            if (!File.Exists(item.TokenPath))
            {
                ShowError("管理 token 不存在：" + item.TokenPath);
                return;
            }
            busy = true;
            refreshButton.Enabled = false;
            ThreadPool.QueueUserWorkItem(delegate {
                try { ApiClient client = new ApiClient(item.Port, item.TokenPath); Dictionary<string, object> status = client.Get("/api/status"); BeginInvoke(new Action(delegate { ApplyStatus(status); })); }
                catch (Exception error) { BeginInvoke(new Action(delegate { busy = false; refreshButton.Enabled = true; ShowError(error.Message); })); }
            });
        }

        private void ApplyStatus(Dictionary<string, object> status)
        {
            busy = false;
            refreshButton.Enabled = true;
            Dictionary<string, object> core = AsDict(status, "core");
            Dictionary<string, object> control = AsDict(status, "control");
            Dictionary<string, object> node = AsDict(status, "node");
            bool running = Bool(core, "running");
            bool connected = Bool(control, "connected");
            string virtualIp = Str(node, "virtual_ip");
            object[] peers = AsArray(status, "peers");
            object[] services = AsArray(status, "services");
            coreLabel.Text = running ? "运行中" : (Str(core, "last_error") == "" ? "已停止" : "已停止 · " + Str(core, "last_error"));
            controlLabel.Text = connected ? "已连接 · " + Str(control, "network") : (Bool(control, "enabled") ? "未连接" : "未启用");
            vipLabel.Text = String.IsNullOrEmpty(virtualIp) ? "—" : virtualIp;
            StringBuilder peerText = new StringBuilder();
            if (peers != null)
            {
                foreach (object value in peers)
                {
                    Dictionary<string, object> peer = value as Dictionary<string, object>;
                    if (peer == null) continue;
                    string name = Str(peer, "name");
                    string ip = Str(peer, "virtual_ip");
                    bool online = Bool(peer, "connected");
                    string path = Str(peer, "path");
                    peerText.AppendLine(name + "    " + ip + "    " + (online ? (path == "" ? "在线" : path) : "离线"));
                }
            }
            peersLabel.Text = peerText.Length > 0 ? peerText.ToString() : "暂无对端";
            StringBuilder serviceText = new StringBuilder();
            if (services != null)
            {
                foreach (object value in services)
                {
                    Dictionary<string, object> service = value as Dictionary<string, object>;
                    if (service == null) continue;
                    serviceText.AppendLine(Str(service, "name") + "    " + Str(service, "protocol") + "/" + Str(service, "port"));
                }
            }
            string serviceSummary = serviceText.Length > 0 ? serviceText.ToString() : "未发布服务";
            overviewServicesLabel.Text = serviceSummary;
            servicesLabel.Text = serviceSummary;
            badge.Text = "● " + (running ? (connected ? "已连接" : "核心运行中") : "未启动");
            badge.ForeColor = running ? (connected ? Theme.Green : Color.Orange) : Theme.Muted;
            startButton.Enabled = !running; stopButton.Enabled = running; restartButton.Enabled = running;
        }

        private void CoreAction(string action)
        {
            Instance item = SelectedInstance();
            if (item == null || busy) return;
            if (action != "start" && MessageBox.Show(this, action == "stop" ? "停止当前核心？" : "重启当前核心？", "LTMesh", MessageBoxButtons.YesNo, MessageBoxIcon.Question) != DialogResult.Yes) return;
            busy = true;
            startButton.Enabled = stopButton.Enabled = restartButton.Enabled = false;
            ThreadPool.QueueUserWorkItem(delegate {
                try
                {
                    ApiClient client = new ApiClient(item.Port, item.TokenPath);
                    client.Post("/api/core/" + action, action != "start");
                    BeginInvoke(new Action(delegate { busy = false; RefreshStatus(); }));
                }
                catch (Exception error)
                {
                    BeginInvoke(new Action(delegate { busy = false; startButton.Enabled = true; stopButton.Enabled = true; restartButton.Enabled = true; ShowError(error.Message); }));
                }
            });
        }

        private void RefreshLogs()
        {
            Instance item = SelectedInstance();
            if (item == null || logsBox == null) return;
            if (!File.Exists(item.TokenPath)) return;
            ThreadPool.QueueUserWorkItem(delegate {
                try
                {
                    ApiClient client = new ApiClient(item.Port, item.TokenPath);
                    Dictionary<string, object> result = client.Get("/api/logs?level=all&limit=200");
                    object[] entries = AsArray(result, "entries");
                    StringBuilder text = new StringBuilder();
                    if (entries != null)
                    {
                        foreach (object value in entries)
                        {
                            Dictionary<string, object> entry = value as Dictionary<string, object>;
                            if (entry == null) continue;
                            text.AppendLine(Str(entry, "time") + "  " + Str(entry, "level") + "  " + (Str(entry, "message") == "" ? Str(entry, "line") : Str(entry, "message")));
                        }
                    }
                    BeginInvoke(new Action(delegate { logsBox.Text = text.Length > 0 ? text.ToString() : "暂无日志"; }));
                }
                catch (Exception error)
                {
                    BeginInvoke(new Action(delegate { logsBox.Text = "无法读取日志：" + error.Message; }));
                }
            });
        }

        private void ShowError(string message)
        {
            if (badge != null) { badge.Text = "● 连接错误"; badge.ForeColor = Theme.Red; }
            if (MessageBox.Show(this, message, "LTMesh", MessageBoxButtons.OK, MessageBoxIcon.Warning) == DialogResult.OK) { }
        }

        private static Dictionary<string, object> AsDict(Dictionary<string, object> parent, string key)
        {
            object value;
            if (parent != null && parent.TryGetValue(key, out value)) return value as Dictionary<string, object> ?? new Dictionary<string, object>();
            return new Dictionary<string, object>();
        }
        private static object[] AsArray(Dictionary<string, object> parent, string key)
        {
            object value;
            if (parent != null && parent.TryGetValue(key, out value)) return value as object[];
            return null;
        }
        private static string Str(Dictionary<string, object> parent, string key)
        {
            object value;
            if (parent != null && parent.TryGetValue(key, out value) && value != null) return Convert.ToString(value);
            return "";
        }
        private static bool Bool(Dictionary<string, object> parent, string key)
        {
            object value;
            if (parent != null && parent.TryGetValue(key, out value) && value is bool) return (bool)value;
            return false;
        }
    }

    static class Program
    {
        [STAThread]
        static void Main()
        {
            Application.EnableVisualStyles();
            Application.SetCompatibleTextRenderingDefault(false);
            try { Application.Run(new MainForm()); }
            catch (Exception error)
            {
                try
                {
                    string directory = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.CommonApplicationData), "ltmesh");
                    Directory.CreateDirectory(directory);
                    File.WriteAllText(Path.Combine(directory, "gui-error.log"), error.ToString());
                }
                catch { }
                MessageBox.Show("LTMesh 无法启动：\r\n" + error.Message + "\r\n\r\n" + error.ToString(), "LTMesh", MessageBoxButtons.OK, MessageBoxIcon.Error);
            }
        }
    }
}
