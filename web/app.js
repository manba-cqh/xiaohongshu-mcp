const app = Vue.createApp({
  mixins: [monitorPanel],
  data: () => ({
    panel: "",
    moreOpen: false,
    login: null,
    username: "",
    qr: "",
    token: "",
    busy: "",
    error: "",
    toast: "",
  }),
  computed: {
    status() {
      return this.login === null ? "待检查" : this.login ? "已登录" : "未登录";
    },
  },
  mounted() {
    document.addEventListener("keydown", this.dismiss);
  },
  beforeUnmount() {
    document.removeEventListener("keydown", this.dismiss);
  },
  methods: {
    togglePanel(name) {
      const previous = this.panel;
      this.panel = previous === name ? "" : name;
      this.error = "";
      if (previous === "settings") {
        this.clearDingForm();
        this.dingTemplate = null;
        this.resetInterval(this.monitorState.seconds);
      }
      if (previous === "login") this.loadMonitor();
    },
    dismiss(event) {
      if (event.key !== "Escape" || this.busy) return;
      if (this.moreOpen) this.moreOpen = false;
      else if (this.dingTemplate) this.dingTemplate = null;
      else if (this.panel) this.togglePanel("");
    },
    flash(text) {
      this.toast = text;
      clearTimeout(this.timer);
      this.timer = setTimeout(() => (this.toast = ""), 3500);
    },
    async run(label, fn) {
      if (this.busy) return;
      this.error = this.toast = "";
      this.busy = label;
      try {
        await fn();
      } catch (e) {
        this.error = e.message;
      } finally {
        this.busy = "";
      }
    },
    async api(path, data, method) {
      const headers = {};
      if (this.token) headers.Authorization = "Bearer " + this.token;
      if (data) headers["Content-Type"] = "application/json";
      const res = await fetch("/api/v1/" + path, {
        method: method || (data ? "POST" : "GET"),
        headers,
        body: data ? JSON.stringify(data) : undefined,
      });
      if (res.status === 401) throw Error("请在账号登录中填写正确的服务访问令牌");
      if (!res.headers.get("content-type")?.includes("json"))
        throw Error("请求失败 HTTP " + res.status);
      const r = await res.json();
      if (!res.ok || !r.success) throw Error(r.error || "操作失败");
      return r.data;
    },
    auth(action) {
      if (action === "cookies" && !confirm("确认清除本地登录状态？")) return;
      this.run("正在更新登录状态", async () => {
        const r = await this.api("login/" + action, null, action === "cookies" ? "DELETE" : "GET");
        this.login = action === "cookies" ? false : r.is_logged_in;
        this.username = r.username || "";
        if (this.login || action === "cookies") this.qr = "";
        else if (r.img) this.qr = r.img;
        this.flash(this.qr ? "请扫码并确认登录" : this.status);
        await this.loadMonitor();
      });
    },
    messageTime(value, compact = false) {
      if (!value) return "";
      const date = new Date(value < 1e12 ? value * 1000 : value);
      if (compact) {
        const today = new Date();
        const time = date.toLocaleTimeString("zh-CN", {timeStyle:"short", hour12:false});
        if (date.toDateString() === today.toDateString()) return time;
        if (date.getFullYear() === today.getFullYear())
          return (date.getMonth()+1) + "月" + date.getDate() + "日 " + time;
      }
      return date.toLocaleString("zh-CN", {dateStyle:"medium",timeStyle:"short"});
    },
  },
});
app.component("ico", {
  props: ["name"],
  template: '<svg class="icon" aria-hidden="true"><use :href="\'/web/icons.svg#\'+name"/></svg>',
});
app.mount("#app");
