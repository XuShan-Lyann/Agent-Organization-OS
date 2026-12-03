// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Installation is always initiated by the user; no background work or cache.
const button = document.getElementById("install");
const hint = document.getElementById("install-hint");
let offer = null;
window.addEventListener("beforeinstallprompt", (event) => {
  event.preventDefault();
  offer = event;
  button.hidden = false;
});
button.addEventListener("click", async () => {
  if (!offer) return;
  const current = offer;
  offer = null;
  button.hidden = true;
  try {
    await current.prompt();
    const result = await current.userChoice;
    hint.textContent = result.outcome === "accepted" ? "浏览器已接受安装请求。" : "已取消安装，可从浏览器菜单再次操作。";
  } catch {
    hint.textContent = "请使用浏览器的应用安装菜单。";
  }
});
window.addEventListener("appinstalled", () => {
  button.hidden = true;
  hint.textContent = "应用已安装。";
});
if (window.matchMedia("(display-mode: standalone)").matches) {
  hint.textContent = "正在独立应用窗口中运行。";
}
