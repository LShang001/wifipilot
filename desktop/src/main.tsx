import React from "react";
import ReactDOM from "react-dom/client";
import App from "./App";
import "./index.css";

// 在 React 挂载前先把主题类加上，避免首屏闪一下浅色。
try {
  if (localStorage.getItem("wifipilot-theme") !== "light") {
    document.documentElement.classList.add("dark");
  }
} catch {
  document.documentElement.classList.add("dark");
}

ReactDOM.createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
);
