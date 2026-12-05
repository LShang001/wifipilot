import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { fileURLToPath, URL } from "node:url";

// Tauri 固定端口，避免开发时前端与 Rust 侧对不上。
export default defineConfig({
  plugins: [react(), tailwindcss()],
  // 与 tsconfig 的 paths 保持一致。
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
  },
  clearScreen: false,
  server: {
    port: 1420,
    strictPort: true,
    // 只监视前端源码：Rust 侧与工具目录的变化不该让 vite 重建，
    // 顺带避开编辑器写文件时的临时目录（会触发 EBUSY 让 vite 崩掉）。
    watch: {
      ignored: ["**/src-tauri/**", "**/.cargo/**", "**/node_modules/**", "**/.git/**", "**/*.tmp*"],
    },
  },
  envPrefix: ["VITE_", "TAURI_"],
  build: {
    target: "es2021",
    outDir: "dist",
    sourcemap: false,
  },
});
