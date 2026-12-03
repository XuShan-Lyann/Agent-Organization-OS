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

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package routers

import (
	"strings"

	"github.com/beego/beego"
	"github.com/the-open-agent/openagent/controllers"
	"github.com/the-open-agent/openagent/internal/commandcenter"
)

func initCommandCenterRoutes() {
	// Reuse the same allowlist used by the host HTTP adapter. Beego path
	// variables have a different syntax from the standard Go ServeMux.
	params := strings.NewReplacer("{", ":", "}", "")
	for _, route := range commandcenter.HostRoutes() {
		methods := make([]string, 0, len(route.Methods))
		for _, method := range route.Methods {
			methods = append(methods, method+":CommandCenter")
		}
		beego.Router(commandcenter.HostPrefix+params.Replace(route.Path), &controllers.ApiController{}, strings.Join(methods, ";"))
	}
	// MCP, Webhook and A2A authenticate with their own workspace/webhook
	// credentials rather than a host session, so they are mounted outside the
	// human allowlist above.
	beego.Router(commandcenter.MCPPath, &controllers.ApiController{}, "post:CommandCenterMCP")
	beego.Router(commandcenter.WebhookPrefix+"/:webhook", &controllers.ApiController{}, "post:CommandCenterWebhook")
	beego.Router(commandcenter.A2APrefix+"/agent-card", &controllers.ApiController{}, "get:CommandCenterA2A")
	beego.Router(commandcenter.A2APrefix+"/tasks", &controllers.ApiController{}, "post:CommandCenterA2A")
	beego.Router(commandcenter.A2APrefix+"/tasks/:project/:task", &controllers.ApiController{}, "get:CommandCenterA2A")
	beego.Router(commandcenter.A2APrefix+"/projects/:project/replay", &controllers.ApiController{}, "get:CommandCenterA2A")
	beego.Router(commandcenter.A2APrefix+"/projects/:project/traces", &controllers.ApiController{}, "get:CommandCenterA2A")
	beego.Router(commandcenter.A2APrefix+"/projects/:project/metrics", &controllers.ApiController{}, "get:CommandCenterA2A")
	beego.Router(commandcenter.A2APrefix+"/projects/:project/attention", &controllers.ApiController{}, "get:CommandCenterA2A")
}
