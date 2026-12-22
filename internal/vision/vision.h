// C interface of the OpenCV helpers used by package vision.
#ifndef KVE_VISION_H
#define KVE_VISION_H

#ifdef __cplusplus
extern "C" {
#endif

typedef struct {
	float pts[8];   // 4 corners x,y in source pixels: top-left, top-right, bottom-right, bottom-left
	float score;    // 0..1, higher is better
	int   found;    // 1 when a quad was found
	int   method;   // 1 contour, 2 yolo+contour, 3 yolo box, 4 feature match
	float box[4];   // yolo box x,y,w,h (method 2/3)
	int   cls;      // yolo class id (COCO: 62 tv, 63 laptop)
	float conf;     // yolo confidence
	int   inliers;  // feature match inliers (method 4)
	int   refined;  // 1 when the corners were fitted to the screen edges
	char  err[256]; // error text, empty when no error
} kve_quad;

typedef struct {
	unsigned char* data;
	int len;
	char err[256];
} kve_buf;

// Find the screen in a JPEG frame. model may be NULL or empty (contour only).
void kve_detect(const unsigned char* jpg, int len, const char* model, float conf_min, kve_quad* out);

// Locate a reference image (e.g. the HDMI capture) in a scene (webcam frame)
// with ORB features and a homography.
void kve_locate(const unsigned char* scene, int slen, const unsigned char* ref, int rlen, kve_quad* out);

// Warp the quad of a JPEG into a w x h JPEG.
void kve_warp(const unsigned char* jpg, int len, const float* pts, int w, int h, int quality, kve_buf* out,
              const unsigned char* ref, int rlen, float* ncc, float* edge, char* err);

// Draw the quad (and yolo box) over a JPEG, for display.
void kve_overlay(const unsigned char* jpg, int len, const kve_quad* q, int quality, kve_buf* out);

// Similarity of two JPEG images (both resized to the same size):
// ncc = normalized cross correlation of grey levels (-1..1),
// edge = correlation of edge maps (structure, robust to colour/exposure).
void kve_compare(const unsigned char* a, int alen, const unsigned char* b, int blen,
                 float* ncc, float* edge, char* err);

void kve_free(unsigned char* p);

#ifdef __cplusplus
}
#endif
#endif
