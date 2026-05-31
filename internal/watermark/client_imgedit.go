package watermark

// Intentionally empty. The original ImgEditClient + DefaultLogoPrompt living
// here was superseded by NanoBananaClient in client_nanobanana.go during the
// Task #6 frontend testing — img_edit returned "Model did not generate
// response" universally for our Idealista photos, while the web portal was
// observed (via DevTools network capture) calling nanoBanana_generate
// directly. This file is kept as an empty stub because the filesystem mount
// blocks deletes; it can be removed manually whenever convenient.
