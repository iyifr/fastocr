package handler

import "github.com/valyala/fasthttp"

// serveSwaggerUI renders the interactive Swagger UI at /docs. The UI assets are
// loaded from a CDN; the spec itself is served locally from /openapi.json.
func (h *Handler) serveSwaggerUI(ctx *fasthttp.RequestCtx) {
	ctx.SetContentType("text/html; charset=utf-8")
	ctx.SetBodyString(swaggerUIHTML)
}

// serveOpenAPI returns the OpenAPI 3.0 specification for the OCR API.
func (h *Handler) serveOpenAPI(ctx *fasthttp.RequestCtx) {
	ctx.SetContentType("application/json")
	ctx.SetBodyString(openAPISpec)
}

const swaggerUIHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>SSP Scan OCR API — Swagger UI</title>
  <link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5/swagger-ui.css">
  <link rel="icon" href="data:,">
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5/swagger-ui-bundle.js" crossorigin></script>
  <script>
    window.onload = function () {
      window.ui = SwaggerUIBundle({
        url: '/openapi.json',
        dom_id: '#swagger-ui',
        deepLinking: true,
        defaultModelsExpandDepth: 1,
        tryItOutEnabled: true
      });
    };
  </script>
</body>
</html>`

const openAPISpec = `{
  "openapi": "3.0.3",
  "info": {
    "title": "SSP Scan OCR API",
    "version": "1.0.0",
    "description": "OCR extraction for MTN SIM start packs (SIM serial + PUK) and Mifi device labels (IMEI). POST /ocr/general returns raw text lines from any jpeg/png. POST /document/ocr rasterizes PDF/PPTX pages and OCRs them. Max upload 50 MB."
  },
  "paths": {
    "/": {
      "get": {
        "summary": "Health check",
        "tags": ["meta"],
        "responses": {
          "200": {
            "description": "Service is healthy",
            "content": {
              "application/json": {
                "schema": { "$ref": "#/components/schemas/HealthResponse" }
              }
            }
          }
        }
      }
    },
    "/ocr/upload": {
      "post": {
        "summary": "Run OCR on an uploaded image file",
        "description": "Upload an image file and select the document type. This is the easiest way to test with a variety of images — no base64 encoding required.",
        "tags": ["ocr"],
        "requestBody": {
          "required": true,
          "content": {
            "multipart/form-data": {
              "schema": {
                "type": "object",
                "required": ["file"],
                "properties": {
                  "file": {
                    "type": "string",
                    "format": "binary",
                    "description": "Image file (jpeg/png) of the SIM pack or Mifi label"
                  },
                  "type": {
                    "type": "string",
                    "enum": ["SIM", "Mifi"],
                    "default": "SIM",
                    "description": "Document type to extract"
                  }
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Extraction result",
            "content": {
              "application/json": {
                "schema": { "$ref": "#/components/schemas/OCRResult" }
              }
            }
          },
          "400": { "description": "Missing or invalid image file" },
          "422": { "description": "Invalid type" }
        }
      }
    },
    "/ocr": {
      "post": {
        "summary": "Run OCR on a base64-encoded image (JSON)",
        "description": "Send a base64-encoded image as JSON. For interactive testing, prefer POST /ocr/upload.",
        "tags": ["ocr"],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": { "$ref": "#/components/schemas/OCRRequest" }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Extraction result",
            "content": {
              "application/json": {
                "schema": { "$ref": "#/components/schemas/OCRResult" }
              }
            }
          },
          "400": { "description": "Missing or invalid base64 image" },
          "422": { "description": "Invalid JSON or type" }
        }
      }
    },
    "/ocr/general/upload": {
      "post": {
        "summary": "Extract text lines from an uploaded image",
        "description": "General OCR: jpeg/png in, reading-order text lines out. No SIM/Mifi field parsing.",
        "tags": ["ocr-general"],
        "requestBody": {
          "required": true,
          "content": {
            "multipart/form-data": {
              "schema": {
                "type": "object",
                "required": ["file"],
                "properties": {
                  "file": {
                    "type": "string",
                    "format": "binary",
                    "description": "Image file (jpeg/png)"
                  }
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Text lines in reading order",
            "content": {
              "application/json": {
                "schema": { "$ref": "#/components/schemas/LinesResult" }
              }
            }
          },
          "400": { "description": "Missing or invalid image file" }
        }
      }
    },
    "/ocr/general": {
      "post": {
        "summary": "Extract text lines from a base64-encoded image",
        "description": "General OCR: jpeg/png in, reading-order text lines out. No SIM/Mifi field parsing. Prefer POST /ocr/general/upload for interactive testing.",
        "tags": ["ocr-general"],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": { "$ref": "#/components/schemas/GeneralOCRRequest" }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Text lines in reading order",
            "content": {
              "application/json": {
                "schema": { "$ref": "#/components/schemas/LinesResult" }
              }
            }
          },
          "400": { "description": "Missing or invalid base64 image" },
          "422": { "description": "Invalid JSON" }
        }
      }
    },
    "/ocr/quality": {
      "post": {
        "summary": "Assess image quality for OCR",
        "description": "Returns sharpness, contrast, brightness, glare and resolution signals for a base64-encoded image.",
        "tags": ["ocr"],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": { "$ref": "#/components/schemas/OCRRequest" }
            }
          }
        },
        "responses": {
          "200": { "description": "Quality assessment" },
          "400": { "description": "Invalid image or resolution too low" }
        }
      }
    },
    "/document/ocr": {
      "post": {
        "summary": "Extract text lines from a PDF or PPTX",
        "description": "Rasterizes each PDF page or PPTX slide at 150 DPI (pdftoppm / LibreOffice), then runs general OCR per page in parallel. Max upload 50 MB. Timeout 60s.",
        "tags": ["document"],
        "requestBody": {
          "required": true,
          "content": {
            "multipart/form-data": {
              "schema": {
                "type": "object",
                "required": ["file"],
                "properties": {
                  "file": {
                    "type": "string",
                    "format": "binary",
                    "description": "PDF or PPTX file"
                  }
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Per-page text lines",
            "content": {
              "application/json": {
                "schema": { "$ref": "#/components/schemas/DocumentResult" }
              }
            }
          },
          "400": { "description": "Missing, empty, or unsupported file" }
        }
      }
    }
  },
  "components": {
    "schemas": {
      "HealthResponse": {
        "type": "object",
        "properties": {
          "message": { "type": "string" },
          "status": { "type": "string", "example": "healthy" }
        }
      },
      "OCRRequest": {
        "type": "object",
        "required": ["image", "type"],
        "properties": {
          "image": { "type": "string", "description": "Base64-encoded image bytes" },
          "type": { "type": "string", "enum": ["SIM", "Mifi"] }
        }
      },
      "OCRResult": {
        "type": "object",
        "properties": {
          "sim_serial": { "type": "string", "nullable": true, "description": "20-digit MTN SIM serial (SIM only)" },
          "puk": { "type": "string", "nullable": true, "description": "8-digit PUK (SIM only)" },
          "imei": { "type": "string", "nullable": true, "description": "IMEI (Mifi only)" },
          "content_ok": { "type": "boolean", "description": "True when all required fields were extracted" },
          "error": { "type": "string" }
        }
      },
      "GeneralOCRRequest": {
        "type": "object",
        "required": ["image"],
        "properties": {
          "image": { "type": "string", "description": "Base64-encoded jpeg/png bytes" }
        }
      },
      "LinesResult": {
        "type": "object",
        "properties": {
          "lines": { "type": "array", "items": { "type": "string" }, "description": "Text lines in reading order" },
          "content_ok": { "type": "boolean", "description": "True when at least one text line was recognized" },
          "error": { "type": "string" }
        }
      },
      "DocumentResult": {
        "type": "object",
        "properties": {
          "pages": {
            "type": "array",
            "items": { "$ref": "#/components/schemas/PageLines" }
          },
          "content_ok": { "type": "boolean", "description": "True when at least one page yielded text" },
          "error": { "type": "string" }
        }
      },
      "PageLines": {
        "type": "object",
        "properties": {
          "page": { "type": "integer", "description": "1-based page or slide number" },
          "lines": { "type": "array", "items": { "type": "string" } }
        }
      }
    }
  }
}`
