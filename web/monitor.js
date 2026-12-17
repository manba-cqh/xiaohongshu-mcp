const monitorPanel = {
  data: () => ({
    monitorState: null,
    monitorView: "comments",
    monitorLinks: "",
    dingWebhook: "",
    dingSecret: "",
    dingEditing: false,
    dingTemplate: null,
    dingPreview: "",
    intervalValue: 60,
    intervalUnit: 60,
    monitorError: "",
    monitorVersion: 0,
    monitorRefreshing: false,
    monitorUpdated: "",
    monitorOffset: 0,
    monitorNote: "",
    monitorUnread: false,
    monitorQuery: "",
    monitorKeyword: "",
    noteQuery: "",
  }),
  computed: {
    intervalSeconds() {
      return this.intervalValue * this.intervalUnit;
    },
    validInterval() {
      return Number.isInteger(this.intervalValue) && this.intervalSeconds >= 10 && this.intervalSeconds <= 31536000;
    },
    roundEstimate() {
      const seconds = Math.max(this.activeNotes * 10, this.intervalSeconds);
      const minutes = Math.floor(seconds / 60);
      const remainder = seconds % 60;
      return (minutes ? minutes + " 分钟" : "") + (remainder ? " " + remainder + " 秒" : "");
    },
    monitoredNotes() {
      return Object.fromEntries((this.monitorState?.notes || []).map(n => [n.id, n]));
    },
    activeNotes() {
      return this.monitorState?.notes.filter(n => !n.paused).length || 0;
    },
    hasFilters() {
      return !!(this.monitorNote || this.monitorKeyword || this.monitorUnread);
    },
    failedNotes() {
      return this.monitorState?.notes.filter(n => n.problem).length || 0;
    },
    filteredNotes() {
      const q = this.noteQuery.toLowerCase().trim();
      return this.monitorState.notes.filter(n =>
        [n.id, n.author, n.title].some(v => v?.toLowerCase().includes(q)));
    },
    monitorParams() {
      return "?" + new URLSearchParams({
        note: this.monitorNote, keyword: this.monitorKeyword,
        unread: this.monitorUnread ? "1" : "0", offset: this.monitorOffset,
      });
    },
  },
  mounted() {
    this.loadMonitor();
    // 只刷新本地记录，不访问平台。
    this.monitorTimer = setInterval(() => {
      if (!document.hidden && !this.busy && !this.monitorRefreshing && this.monitorState?.enabled)
        this.loadMonitor();
    }, 15000);
  },
  beforeUnmount() { clearInterval(this.monitorTimer); },
  methods: {
    editDingTemplate() {
      if (this.dingTemplate) {
        this.dingTemplate = null;
        return;
      }
      this.run("读取模板", async () => {
        const data = await this.api("monitor/dingtalk-template");
        this.dingTemplate = {...data, draft: {...data.current}};
        this.dingPreview = "";
      });
    },
    insertDingField(key, field) {
      const input = this.$refs[key];
      input.setRangeText("{" + field + "}", input.selectionStart, input.selectionEnd, "end");
      this.dingTemplate.draft[key] = input.value;
      this.dingPreview = "";
      input.focus();
    },
    previewDingTemplate() {
      this.run("生成预览", async () => {
        this.dingPreview = await this.api("monitor/dingtalk-preview", {template:this.dingTemplate.draft});
      });
    },
    saveDingTemplate() {
      this.run("正在保存", async () => {
        await this.api("monitor/dingtalk-template", {template:this.dingTemplate.draft});
        this.dingTemplate = null;
        this.flash("模板已保存，下一条通知生效");
      });
    },
    clearDingForm() {
      this.dingWebhook = this.dingSecret = "";
      this.dingEditing = false;
    },
    saveDing() {
      this.monitorUpdate("dingtalk", {
        webhook: this.dingWebhook, secret: this.dingSecret, enabled: false,
      }, "配置已保存，请打开钉钉通知开关", () => this.clearDingForm());
    },
    toggleDing() {
      const enabled = !this.monitorState.ding_enabled;
      if (enabled && !confirm("开启后将向该群推送新评论和笔记检查失败提醒。若新评论模板包含笔记链接，群成员将收到带 xsec_token 的完整分享链接。确认开启？")) return;
      this.monitorUpdate("dingtalk", {enabled}, enabled ? "钉钉通知已开启" : "钉钉通知已关闭");
    },
    async refreshMonitor() {
      if (this.monitorRefreshing) return;
      this.monitorRefreshing = true;
      const previous = this.monitorState;
      const firstPage = this.monitorOffset === 0;
      if (this.monitorView === "comments") this.monitorOffset = 0;
      try {
        if (!await this.loadMonitor()) return;
        if (this.monitorView === "notes") return this.flash("已刷新本地监控名单");
        const added = this.monitorState.total - previous.total;
        const result = added > 0 ? "新增 " + added + " 条记录" :
          this.monitorState.through === previous.through ? "暂无新增记录" : "记录已更新";
        this.flash((firstPage ? "已刷新" : "已返回第一页") + "，" + result);
      } finally {
        this.monitorRefreshing = false;
      }
    },
    async changeMonitorPage(offset) {
      this.monitorOffset = offset;
      if (await this.loadMonitor()) {
        await this.$nextTick();
        this.$refs.monitorResults?.scrollIntoView({block:"start"});
      }
    },
    async loadMonitor() {
      const version = ++this.monitorVersion;
      try {
        const data = await this.api("monitor" + this.monitorParams);
        if (version !== this.monitorVersion) return;
        if (this.monitorOffset && this.monitorOffset >= data.total) {
          this.monitorOffset = 0;
          return this.loadMonitor();
        }
        if (this.monitorState?.seconds !== data.seconds) this.resetInterval(data.seconds);
        if (!this.monitorState && !data.notes.length && !this.panel) this.panel = "import";
        this.monitorState = data;
        this.monitorUpdated = new Date().toLocaleTimeString("zh-CN", {hour12:false});
        this.monitorError = "";
        return true;
      } catch (e) {
        if (version === this.monitorVersion) this.monitorError = e.message;
      }
    },
    monitorUpdate(action, data, message, after) {
      this.run("正在保存", async () => {
        await this.api("monitor/" + action, data);
        after?.();
        await this.loadMonitor();
        if (message) this.flash(message);
      });
    },
    addMonitorLinks() {
      const links = this.monitorLinks.split(/\r?\n/).map(s => s.trim()).filter(Boolean);
      this.monitorUpdate("import", {links}, "名单已更新", () => {
        this.monitorLinks = "";
        this.panel = "";
        this.monitorView = "notes";
        this.noteQuery = "";
      });
    },
    toggleMonitor() {
      const {seconds, enabled} = this.monitorState;
      this.monitorUpdate("settings", {seconds, enabled:!enabled}, enabled ? "监控已暂停" : "监控已启动");
    },
    resetInterval(seconds) {
      this.intervalUnit = seconds % 60 === 0 ? 60 : 1;
      this.intervalValue = seconds / this.intervalUnit;
    },
    configureMonitor() {
      const seconds = this.intervalSeconds;
      if (!this.validInterval)
        return this.error = "请输入整数，间隔最短 10 秒，最长 365 天";
      this.monitorUpdate("settings", {seconds, enabled:this.monitorState.enabled}, "监控设置已保存");
    },
    removeMonitor(n) {
      if (!confirm("移除「" + (n.title || n.id) + "」并删除这篇笔记在本机保存的评论？")) return;
      this.monitorUpdate("remove", {id:n.id}, "已移除", () => {
        if (this.monitorNote === n.id) this.monitorNote = "";
      });
    },
    retryTime(at) {
      if (at <= Date.now()) return "已到重试时间，优先排队中";
      return new Date(at).toLocaleTimeString("zh-CN", {hour12:false}) + " 起优先重试";
    },
    retryMonitor(n) {
      this.run("正在重新检查这篇笔记", async () => {
        await this.api("monitor/retry", {id:n.id});
        await this.loadMonitor();
        if (this.monitorError) return;
        const note = this.monitoredNotes[n.id];
        if (note?.problem) this.error = note.problem;
        else if (note?.checked) this.flash("读取成功，定时监控仍保持暂停");
      });
    },
    filterMonitor(offset = 0) {
      this.monitorOffset = offset;
      this.monitorKeyword = this.monitorQuery.trim();
      this.loadMonitor();
    },
    showNoteComments(n = null) {
      this.monitorView = "comments";
      this.monitorNote = n?.id || "";
      this.monitorQuery = "";
      this.monitorUnread = false;
      this.filterMonitor();
      this.$refs.monitorResults?.scrollIntoView({block:"nearest"});
    },
    markMonitorRead() {
      if (confirm("将当前筛选结果中的所有评论（含其他页）标记为已读？"))
        this.monitorUpdate("read-matching" + this.monitorParams,
          {seq:this.monitorState.through}, "已标为已读");
    },
    exportMonitor() {
      const rows = [["评论时间", "笔记 ID", "笔记标题", "作者", "评论用户", "评论内容", "状态"]];
      for (const c of this.monitorState.comments) {
        const n = this.monitoredNotes[c.note];
        rows.push([this.messageTime(c.created), n.id, n.title, n.author, c.nickname,
          c.body, c.unread ? "未读" : "已读"]);
      }
      const cell = v => {
        let s = String(v);
        if (/^\s*[=+@-]/.test(s)) s = "'" + s;
        return '"' + s.replaceAll('"','""') + '"';
      };
      const csv = rows.map(row => row.map(cell).join(",")).join("\r\n");
      const a = document.createElement("a");
      a.href = URL.createObjectURL(new Blob(["\uFEFF", csv], {type:"text/csv;charset=utf-8"}));
      a.download = "笔记评论-" + new Date().toISOString().slice(0,10) + ".csv";
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 1000);
    },
  },
};

