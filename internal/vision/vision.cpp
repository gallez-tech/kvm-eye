//go:build cgo && !nocv

// OpenCV helpers for kvm-eye: screen detection (contours, brightness, YOLO),
// feature matching against a reference frame, perspective warp, comparison.
// OpenCV 5 moved the feature and homography APIs to new modules.

#include "vision.h"

#include <opencv2/core.hpp>
#include <opencv2/imgproc.hpp>
#include <opencv2/imgcodecs.hpp>
#include <opencv2/dnn.hpp>
#if CV_VERSION_MAJOR >= 5
#include <opencv2/features.hpp>
#include <opencv2/geometry.hpp>
#else
#include <opencv2/features2d.hpp>
#include <opencv2/calib3d.hpp>
#endif

#include <algorithm>
#include <cmath>
#include <cstdlib>
#include <cstdio>
#include <cstring>
#include <mutex>
#include <string>
#include <vector>

namespace {

void set_err(char* dst, const std::string& msg) {
	std::strncpy(dst, msg.c_str(), 255);
	dst[255] = 0;
}

cv::Mat decode(const unsigned char* data, int len, int flags = cv::IMREAD_COLOR) {
	if (!data || len <= 0) return cv::Mat();
	cv::Mat buf(1, len, CV_8U, const_cast<unsigned char*>(data));
	return cv::imdecode(buf, flags);
}

bool encode(const cv::Mat& img, int quality, kve_buf* out) {
	std::vector<uchar> enc;
	std::vector<int> params = {cv::IMWRITE_JPEG_QUALITY, quality};
	if (!cv::imencode(".jpg", img, enc, params)) {
		set_err(out->err, "imencode failed");
		return false;
	}
	out->data = static_cast<unsigned char*>(std::malloc(enc.size()));
	std::memcpy(out->data, enc.data(), enc.size());
	out->len = static_cast<int>(enc.size());
	return true;
}

// Order 4 points: top-left, top-right, bottom-right, bottom-left.
std::vector<cv::Point2f> order(const std::vector<cv::Point2f>& p) {
	std::vector<cv::Point2f> r(4);
	auto sum = [](const cv::Point2f& a) { return a.x + a.y; };
	auto dif = [](const cv::Point2f& a) { return a.y - a.x; };
	r[0] = *std::min_element(p.begin(), p.end(), [&](auto& a, auto& b) { return sum(a) < sum(b); });
	r[2] = *std::max_element(p.begin(), p.end(), [&](auto& a, auto& b) { return sum(a) < sum(b); });
	r[1] = *std::min_element(p.begin(), p.end(), [&](auto& a, auto& b) { return dif(a) < dif(b); });
	r[3] = *std::max_element(p.begin(), p.end(), [&](auto& a, auto& b) { return dif(a) < dif(b); });
	return r;
}

struct Candidate {
	std::vector<cv::Point2f> pts; // ordered, in ROI-small coordinates
	double score = -1;
};

// Reduce a contour to 4 points by increasing the approximation tolerance.
bool to_quad(const std::vector<cv::Point>& contour, std::vector<cv::Point>& quad) {
	std::vector<cv::Point> hull;
	cv::convexHull(contour, hull);
	double peri = cv::arcLength(hull, true);
	for (double eps = 0.01; eps <= 0.12; eps += 0.01) {
		cv::approxPolyDP(hull, quad, eps * peri, true);
		if (quad.size() == 4) return true;
		if (quad.size() < 4) return false;
	}
	return false;
}

double corner_angle(cv::Point2f a, cv::Point2f b, cv::Point2f c) {
	// angle at b, degrees
	cv::Point2f u = a - b, v = c - b;
	double d = std::sqrt(u.dot(u) * v.dot(v));
	if (d <= 0) return 0;
	double cosv = std::max(-1.0, std::min(1.0, (double)u.dot(v) / d));
	return std::acos(cosv) * 180.0 / CV_PI;
}

// Plausible screen shape: aspect, balanced opposite sides, near-right angles.
bool geom_ok(const std::vector<cv::Point2f>& pts) {
	auto o = order(pts);
	std::vector<cv::Point2f> poly(o.begin(), o.end());
	if (!cv::isContourConvex(poly)) return false;
	double top = cv::norm(o[1] - o[0]), bottom = cv::norm(o[2] - o[3]);
	double left = cv::norm(o[3] - o[0]), right = cv::norm(o[2] - o[1]);
	double w = (top + bottom) / 2, h = (left + right) / 2;
	if (h < 1 || w / h < 1.2 || w / h > 2.8) return false;
	if (std::min(top, bottom) / std::max(top, bottom) < 0.6 || std::min(left, right) / std::max(left, right) < 0.6)
		return false;
	for (int i = 0; i < 4; i++) {
		if (std::fabs(corner_angle(o[(i + 3) % 4], o[i], o[(i + 1) % 4]) - 90.0) > 35) return false;
	}
	return true;
}

// Score a quad as a screen: size, aspect, right-ish angles, how well the
// source region fills it, and a lit/colourful inside framed by a darker ring.
double score_quad(const cv::Mat& gray, const cv::Mat& sat, const std::vector<cv::Point>& quad, double fill,
                  double roiArea) {
	double area = std::fabs(cv::contourArea(quad));
	double ratio = area / roiArea;
	if (ratio < 0.02 || ratio > 0.97) return -1;
	std::vector<cv::Point2f> fp;
	for (auto& p : quad) fp.emplace_back((float)p.x, (float)p.y);
	auto o = order(fp);
	double top = cv::norm(o[1] - o[0]), bottom = cv::norm(o[2] - o[3]);
	double left = cv::norm(o[3] - o[0]), right = cv::norm(o[2] - o[1]);
	double w = (top + bottom) / 2, h = (left + right) / 2;
	if (h < 1) return -1;
	double aspect = w / h;
	if (aspect < 1.3 || aspect > 2.6) return -1;
	double sideBalance = std::min(top, bottom) / std::max(top, bottom) * std::min(left, right) / std::max(left, right);
	if (sideBalance < 0.55) return -1;
	double worst = 0;
	for (int i = 0; i < 4; i++) {
		double a = corner_angle(o[(i + 3) % 4], o[i], o[(i + 1) % 4]);
		worst = std::max(worst, std::fabs(a - 90.0));
	}
	if (worst > 35) return -1;
	if (fill < 0.7) return -1;

	cv::Mat mask = cv::Mat::zeros(gray.size(), CV_8U);
	std::vector<std::vector<cv::Point>> polys = {quad};
	cv::fillPoly(mask, polys, cv::Scalar(255));
	cv::Mat ring;
	int k = std::max(5, (int)(std::sqrt(area) * 0.05));
	cv::dilate(mask, ring, cv::getStructuringElement(cv::MORPH_RECT, cv::Size(k, k)));
	ring = ring - mask;
	double inside = cv::mean(gray, mask)[0];
	double around = cv::countNonZero(ring) > 0 ? cv::mean(gray, ring)[0] : inside;
	double satIn = cv::mean(sat, mask)[0], satOut = cv::countNonZero(ring) > 0 ? cv::mean(sat, ring)[0] : satIn;
	double contrast = (inside - around) / 255.0;    // lit screen in a dark bezel
	double colour = (satIn - satOut) / 255.0;        // screen content more colourful than the frame
	double aspectFit = 1.0 - std::min(1.0, std::fabs(aspect - 1.7) / 1.0);
	double s = 0.30 * std::min(1.0, ratio * 4.0) + 0.25 * std::max(-0.5, std::min(1.0, contrast * 3.0)) +
	           0.10 * std::max(-0.5, std::min(1.0, colour * 3.0)) + 0.15 * aspectFit + 0.20 * (fill - 0.7) / 0.3;
	s *= (0.7 + 0.3 * sideBalance) * (1.0 - worst / 90.0);
	return s;
}

// Find the best screen-like quad in a BGR image (already cropped to the ROI).
Candidate find_quad(const cv::Mat& bgr) {
	Candidate best;
	cv::Mat gray, hsv, sat;
	cv::cvtColor(bgr, gray, cv::COLOR_BGR2GRAY);
	cv::cvtColor(bgr, hsv, cv::COLOR_BGR2HSV);
	cv::extractChannel(hsv, sat, 1);
	double roiArea = (double)gray.cols * gray.rows;
	std::vector<std::vector<cv::Point>> contours;
	std::vector<cv::Vec4i> hier;

	auto consider = [&](const std::vector<cv::Point>& c) {
		double ca = cv::contourArea(c);
		if (ca < roiArea * 0.015) return;
		std::vector<cv::Point> quad;
		if (!to_quad(c, quad)) return;
		double qa = std::fabs(cv::contourArea(quad));
		if (qa <= 0) return;
		double fill = std::min(1.0, ca / qa);
		double s = score_quad(gray, sat, quad, fill, roiArea);
		if (s > best.score) {
			std::vector<cv::Point2f> fp;
			for (auto& p : quad) fp.emplace_back((float)p.x, (float)p.y);
			best.pts = order(fp);
			best.score = s;
		}
	};
	auto regions = [&](const cv::Mat& bin, bool holesOnly) {
		cv::Mat b;
		cv::morphologyEx(bin, b, cv::MORPH_OPEN, cv::getStructuringElement(cv::MORPH_RECT, cv::Size(3, 3)));
		contours.clear();
		hier.clear();
		cv::findContours(b, contours, hier, holesOnly ? cv::RETR_CCOMP : cv::RETR_EXTERNAL, cv::CHAIN_APPROX_SIMPLE);
		for (size_t i = 0; i < contours.size(); i++)
			if (!holesOnly || hier[i][3] >= 0) consider(contours[i]);
	};

	cv::Mat blur;
	cv::GaussianBlur(gray, blur, cv::Size(5, 5), 0);
	// 1. Edges (bezel outline).
	for (auto th : {std::pair<int, int>{30, 90}, std::pair<int, int>{60, 160}}) {
		cv::Mat edges;
		cv::Canny(blur, edges, th.first, th.second);
		cv::dilate(edges, edges, cv::getStructuringElement(cv::MORPH_RECT, cv::Size(3, 3)));
		contours.clear();
		cv::findContours(edges, contours, cv::RETR_LIST, cv::CHAIN_APPROX_SIMPLE);
		for (auto& c : contours) consider(c);
	}
	// 2. Threshold sweep: bright regions (lit screen) and holes in dark
	//    regions (screen inside a dark bezel).
	cv::Mat bin;
	for (int t = 50; t <= 230; t += 20) {
		cv::threshold(blur, bin, t, 255, cv::THRESH_BINARY);
		regions(bin, false);
		cv::threshold(blur, bin, t, 255, cv::THRESH_BINARY_INV);
		regions(bin, true);
	}
	// 3. Colourful regions (screen content against white or grey surroundings).
	cv::Mat sblur;
	cv::GaussianBlur(sat, sblur, cv::Size(5, 5), 0);
	cv::threshold(sblur, bin, 0, 255, cv::THRESH_BINARY | cv::THRESH_OTSU);
	cv::morphologyEx(bin, bin, cv::MORPH_CLOSE, cv::getStructuringElement(cv::MORPH_RECT, cv::Size(15, 15)));
	regions(bin, false);
	return best;
}

struct Yolo {
	std::mutex mu;
	std::string path;
	cv::dnn::Net net;
	bool ok = false;
};
Yolo g_yolo;

// Run YOLO (v8/11 ONNX export, output 1x84xN) and keep the best laptop/tv box.
bool run_yolo(const cv::Mat& img, const char* model, float conf_min, kve_quad* out, std::string& err) {
	std::lock_guard<std::mutex> lock(g_yolo.mu);
	if (!g_yolo.ok || g_yolo.path != model) {
		try {
			g_yolo.net = cv::dnn::readNetFromONNX(model);
			g_yolo.path = model;
			g_yolo.ok = true;
		} catch (const cv::Exception& e) {
			err = std::string("load model: ") + e.what();
			g_yolo.ok = false;
			return false;
		}
	}
	const int S = 640;
	double r = std::min((double)S / img.cols, (double)S / img.rows);
	int nw = (int)std::round(img.cols * r), nh = (int)std::round(img.rows * r);
	cv::Mat resized, canvas(S, S, CV_8UC3, cv::Scalar(114, 114, 114));
	cv::resize(img, resized, cv::Size(nw, nh));
	int px = (S - nw) / 2, py = (S - nh) / 2;
	resized.copyTo(canvas(cv::Rect(px, py, nw, nh)));
	cv::Mat blob = cv::dnn::blobFromImage(canvas, 1.0 / 255.0, cv::Size(S, S), cv::Scalar(), true, false);
	cv::Mat outm;
	try {
		g_yolo.net.setInput(blob);
		outm = g_yolo.net.forward();
	} catch (const cv::Exception& e) {
		err = std::string("yolo forward: ") + e.what();
		return false;
	}
	if (outm.dims != 3 || outm.size[1] < 84) {
		err = "unexpected yolo output shape";
		return false;
	}
	int rows = outm.size[1], n = outm.size[2];
	const float* d = outm.ptr<float>();
	float bestConf = 0;
	int bestJ = -1, bestCls = -1;
	for (int j = 0; j < n; j++) {
		for (int cls : {63, 62}) { // laptop, tv (monitor)
			float s = d[(4 + cls) * n + j];
			// Prefer laptop over tv at equal confidence.
			float adj = cls == 63 ? s : s * 0.95f;
			if (adj > bestConf) {
				bestConf = adj;
				bestJ = j;
				bestCls = cls;
			}
		}
	}
	(void)rows;
	if (bestJ < 0 || bestConf < conf_min) return false;
	float cx = d[0 * n + bestJ], cy = d[1 * n + bestJ], w = d[2 * n + bestJ], h = d[3 * n + bestJ];
	float x0 = (float)((cx - w / 2 - px) / r), y0 = (float)((cy - h / 2 - py) / r);
	float bw = (float)(w / r), bh = (float)(h / r);
	x0 = std::max(0.f, x0);
	y0 = std::max(0.f, y0);
	bw = std::min(bw, img.cols - x0);
	bh = std::min(bh, img.rows - y0);
	out->box[0] = x0;
	out->box[1] = y0;
	out->box[2] = bw;
	out->box[3] = bh;
	out->cls = bestCls;
	out->conf = bestConf;
	return true;
}

// Brightness for screen edges: max(B, G, R). A blue or coloured screen is
// bright here even when its grey level equals that of the bezel.
cv::Mat value_channel(const cv::Mat& bgr) {
	std::vector<cv::Mat> ch;
	cv::split(bgr, ch);
	cv::Mat v = cv::max(ch[0], cv::max(ch[1], ch[2]));
	return v;
}

// Intersection of two lines given as fitLine vectors (vx, vy, x0, y0).
bool intersect(const cv::Vec4f& a, const cv::Vec4f& b, cv::Point2f& out) {
	double den = a[0] * b[1] - a[1] * b[0];
	if (std::fabs(den) < 1e-6) return false;
	double t = ((b[2] - a[2]) * b[1] - (b[3] - a[3]) * b[0]) / den;
	out = cv::Point2f((float)(a[2] + t * a[0]), (float)(a[3] + t * a[1]));
	return true;
}

// Refine a quad (top-left, top-right, bottom-right, bottom-left, full
// resolution) to the real edges of the screen: along each side, find where
// the picture steps from the lit screen (inside) to the dark bezel (outside),
// fit a line through those points (Huber, robust to cables in front), and
// take the corners where the four lines cross. Returns false and keeps q when
// the edges are not clear enough.
bool refine_quad(const cv::Mat& gray, std::vector<cv::Point2f>& q) {
	cv::Mat g;
	cv::GaussianBlur(gray, g, cv::Size(3, 3), 0);
	auto cur = q;
	for (int iter = 0; iter < 3; iter++) {
		cv::Point2f c = (cur[0] + cur[1] + cur[2] + cur[3]) * 0.25f;
		double w = (cv::norm(cur[1] - cur[0]) + cv::norm(cur[2] - cur[3])) / 2;
		double h = (cv::norm(cur[3] - cur[0]) + cv::norm(cur[2] - cur[1])) / 2;
		double R = std::max(4.0, std::min(w, h) * (iter == 0 ? 0.09 : iter == 1 ? 0.03 : 0.012));
		std::vector<cv::Vec4f> lines(4);
		int good = 0;
		for (int i = 0; i < 4; i++) {
			cv::Point2f a = cur[i], b = cur[(i + 1) % 4];
			cv::Point2f d = b - a;
			float len = std::sqrt(d.dot(d));
			if (len < 10) return false;
			d *= 1.0f / len;
			cv::Point2f n(-d.y, d.x);
			if (n.dot((a + b) * 0.5f - c) < 0) n = -n; // outward
			std::vector<cv::Point2f> pts;
			const int N = 80;
			for (int k = 0; k < N; k++) {
				float t = 0.05f + 0.90f * k / (N - 1);
				cv::Point2f p = a + (b - a) * t;
				// Step detector on bands: mean brightness 3-9 px inside minus
				// 3-9 px outside. A thin dark rim in front of a bright window
				// does not pass (its outside band is bright).
				auto at = [&](cv::Point2f x, float& v) {
					int xi = cvRound(x.x), yi = cvRound(x.y);
					if (xi < 0 || yi < 0 || xi >= g.cols || yi >= g.rows) return false;
					v = g.at<uchar>(yi, xi);
					return true;
				};
				float best = 0;
				cv::Point2f bestP;
				for (double sft = -R; sft <= R; sft += 0.5) {
					cv::Point2f x = p + n * (float)sft;
					float in = 0, outv = 0, v;
					bool ok = true;
					for (int o : {3, 6, 9}) {
						ok = ok && at(x - n * (float)o, v);
						in += v;
						ok = ok && at(x + n * (float)o, v);
						outv += v;
					}
					if (!ok) continue;
					float step = (in - outv) / 3.0f;
					if (step > best) {
						best = step;
						bestP = x;
					}
				}
				if (best > 12) pts.push_back(bestP);
			}
			if ((int)pts.size() < N * 0.3) {
				// Keep the current side.
				lines[i] = cv::Vec4f(d.x, d.y, a.x, a.y);
				continue;
			}
			cv::fitLine(pts, lines[i], cv::DIST_HUBER, 0, 0.01, 0.01);
			good++;
			if (std::getenv("KVE_DEBUG")) {
				std::sort(pts.begin(), pts.end(), [&](auto& u, auto& v) { return (u - a).dot(d) < (v - a).dot(d); });
				std::fprintf(stderr, "iter %d side %d R=%.0f pts=%zu first=(%.0f,%.0f) mid=(%.0f,%.0f) last=(%.0f,%.0f)\n", iter, i, R,
				             pts.size(), pts.front().x, pts.front().y, pts[pts.size() / 2].x, pts[pts.size() / 2].y,
				             pts.back().x, pts.back().y);
			}
		}
		if (good < 3) return false;
		std::vector<cv::Point2f> nq(4);
		for (int i = 0; i < 4; i++) {
			if (!intersect(lines[(i + 3) % 4], lines[i], nq[i])) return false;
		}
		for (int i = 0; i < 4; i++) {
			if (cv::norm(nq[i] - cur[i]) > R * 2.5) return false; // ran off to another edge
		}
		if (!geom_ok(nq)) return false;
		cur = nq;
	}
	q = cur;
	return true;
}

void fill(kve_quad* out, const std::vector<cv::Point2f>& pts, double scale, cv::Point2f off) {
	for (int i = 0; i < 4; i++) {
		out->pts[2 * i] = (float)(pts[i].x / scale + off.x);
		out->pts[2 * i + 1] = (float)(pts[i].y / scale + off.y);
	}
}

void refine_out(const cv::Mat& gray, kve_quad* out) {
	std::vector<cv::Point2f> q(4);
	for (int i = 0; i < 4; i++) q[i] = cv::Point2f(out->pts[2 * i], out->pts[2 * i + 1]);
	if (refine_quad(gray, q)) {
		for (int i = 0; i < 4; i++) {
			out->pts[2 * i] = q[i].x;
			out->pts[2 * i + 1] = q[i].y;
		}
		out->refined = 1;
	}
}

} // namespace

extern "C" {

void kve_free(unsigned char* p) { std::free(p); }

void kve_detect(const unsigned char* jpg, int len, const char* model, float conf_min, kve_quad* out) {
	std::memset(out, 0, sizeof(*out));
	out->cls = -1;
	try {
		cv::Mat img = decode(jpg, len);
		if (img.empty()) {
			set_err(out->err, "cannot decode image");
			return;
		}
		cv::Rect roi(0, 0, img.cols, img.rows);
		bool haveBox = false;
		if (model && model[0]) {
			std::string err;
			haveBox = run_yolo(img, model, conf_min, out, err);
			if (!err.empty()) set_err(out->err, err);
			if (haveBox) {
				// The laptop box includes the keyboard: search the screen inside a
				// slightly enlarged box.
				int mx = (int)(out->box[2] * 0.05), my = (int)(out->box[3] * 0.05);
				roi = cv::Rect((int)out->box[0] - mx, (int)out->box[1] - my, (int)out->box[2] + 2 * mx,
				               (int)out->box[3] + 2 * my) &
				      cv::Rect(0, 0, img.cols, img.rows);
			}
		}
		cv::Mat sub = img(roi);
		double scale = std::min(1.0, 960.0 / std::max(sub.cols, sub.rows));
		cv::Mat small;
		cv::resize(sub, small, cv::Size(), scale, scale, cv::INTER_AREA);
		Candidate c = find_quad(small);
		if (c.score > 0.15) {
			fill(out, c.pts, scale, cv::Point2f((float)roi.x, (float)roi.y));
			out->score = (float)std::min(1.0, c.score);
			out->found = 1;
			out->method = haveBox ? 2 : 1;
			refine_out(value_channel(img), out);
			return;
		}
		if (haveBox) {
			// No quad: the upper ~58% of a laptop box is the screen, roughly.
			float x = out->box[0], y = out->box[1], w = out->box[2], h = out->box[3];
			if (out->cls == 63) h *= 0.58f;
			float p[8] = {x, y, x + w, y, x + w, y + h, x, y + h};
			std::memcpy(out->pts, p, sizeof(p));
			out->score = out->conf * 0.5f;
			out->found = 1;
			out->method = 3;
			refine_out(value_channel(img), out);
		}
	} catch (const cv::Exception& e) {
		set_err(out->err, e.what());
	}
}

void kve_locate(const unsigned char* scene, int slen, const unsigned char* ref, int rlen, kve_quad* out) {
	std::memset(out, 0, sizeof(*out));
	out->cls = -1;
	try {
		cv::Mat s = decode(scene, slen, cv::IMREAD_GRAYSCALE), r = decode(ref, rlen, cv::IMREAD_GRAYSCALE);
		if (s.empty() || r.empty()) {
			set_err(out->err, "cannot decode image");
			return;
		}
		double ss = std::min(1.0, 1280.0 / std::max(s.cols, s.rows));
		double rs = std::min(1.0, 960.0 / std::max(r.cols, r.rows));
		cv::Mat sS, rS;
		cv::resize(s, sS, cv::Size(), ss, ss, cv::INTER_AREA);
		cv::resize(r, rS, cv::Size(), rs, rs, cv::INTER_AREA);
		cv::equalizeHist(sS, sS);
		cv::equalizeHist(rS, rS);
		auto orb = cv::ORB::create(3000);
		std::vector<cv::KeyPoint> ks, kr;
		cv::Mat ds, dr;
		orb->detectAndCompute(sS, cv::noArray(), ks, ds);
		orb->detectAndCompute(rS, cv::noArray(), kr, dr);
		if (ds.empty() || dr.empty()) {
			set_err(out->err, "no features");
			return;
		}
		cv::BFMatcher matcher(cv::NORM_HAMMING);
		std::vector<std::vector<cv::DMatch>> knn;
		matcher.knnMatch(dr, ds, knn, 2);
		std::vector<cv::Point2f> pr, ps;
		for (auto& m : knn) {
			if (m.size() == 2 && m[0].distance < 0.78f * m[1].distance) {
				pr.push_back(kr[m[0].queryIdx].pt);
				ps.push_back(ks[m[0].trainIdx].pt);
			}
		}
		if (pr.size() < 12) {
			set_err(out->err, "not enough matches: " + std::to_string(pr.size()));
			return;
		}
		cv::Mat mask;
		cv::Mat H = cv::findHomography(pr, ps, cv::RANSAC, 6.0, mask);
		if (H.empty()) {
			set_err(out->err, "no homography");
			return;
		}
		int inl = cv::countNonZero(mask);
		std::vector<cv::Point2f> corners = {{0, 0}, {(float)rS.cols, 0}, {(float)rS.cols, (float)rS.rows}, {0, (float)rS.rows}};
		std::vector<cv::Point2f> proj;
		cv::perspectiveTransform(corners, proj, H);
		for (int i = 0; i < 4; i++) {
			out->pts[2 * i] = (float)(proj[i].x / ss);
			out->pts[2 * i + 1] = (float)(proj[i].y / ss);
		}
		out->inliers = inl;
		out->score = (float)inl / (float)pr.size();
		bool shape = geom_ok(proj);
		out->found = (inl >= 12 && out->score >= 0.3f && shape) ? 1 : 0;
		out->method = 4;
		if (out->found) refine_out(value_channel(decode(scene, slen)), out);
		if (!out->found)
			set_err(out->err, std::string(shape ? "weak match: " : "implausible shape, ") + std::to_string(inl) + " inliers");
	} catch (const cv::Exception& e) {
		set_err(out->err, e.what());
	}
}

static bool constant_image(const cv::Mat& img) {
	double low, high;
	cv::minMaxLoc(img, &low, &high);
	return low == high;
}

static void compare_gray(cv::Mat A, cv::Mat B, float* ncc, float* edge, char* err) {
	if (A.empty() || B.empty()) {
		set_err(err, "cannot decode image");
		return;
	}
	cv::Size sz(320, 180);
	cv::resize(A, A, sz, 0, 0, cv::INTER_AREA);
	cv::resize(B, B, sz, 0, 0, cv::INTER_AREA);
	// Normalized correlation is undefined for a constant template and
	// OpenCV reports a perfect match. Compare solid frames by brightness
	// before equalization, using the display monitor's 24-level tolerance.
	bool flatA = constant_image(A), flatB = constant_image(B);
	if (flatA || flatB) {
		bool same = flatA && flatB && std::abs(A.at<uchar>(0, 0) - B.at<uchar>(0, 0)) <= 24;
		*ncc = *edge = same ? 1.f : 0.f;
		return;
	}
	cv::equalizeHist(A, A);
	cv::equalizeHist(B, B);
	cv::Mat ea, eb;
	cv::Canny(A, ea, 50, 150);
	cv::Canny(B, eb, 50, 150);
	cv::GaussianBlur(ea, ea, cv::Size(15, 15), 0);
	cv::GaussianBlur(eb, eb, cv::Size(15, 15), 0);
	// The two framings differ a little (bezel in the quad, cropped edge):
	// search one image, shrunk from 100% to 76%, inside the other, both ways.
	auto best = [](const cv::Mat& big, const cv::Mat& small) {
		double m = -1;
		for (double sc = 1.0; sc >= 0.76; sc -= 0.04) {
			cv::Mat t, res;
			cv::resize(small, t, cv::Size(), sc, sc, cv::INTER_AREA);
			if (constant_image(t)) continue;
			cv::matchTemplate(big, t, res, cv::TM_CCOEFF_NORMED);
			double mx;
			cv::minMaxLoc(res, nullptr, &mx);
			m = std::max(m, mx);
		}
		return m;
	};
	*ncc = (float)std::max(best(A, B), best(B, A));
	bool noEdgesA = constant_image(ea), noEdgesB = constant_image(eb);
	if (noEdgesA || noEdgesB) {
		*edge = noEdgesA && noEdgesB ? *ncc : 0.f;
	} else {
		*edge = (float)std::max(best(ea, eb), best(eb, ea));
	}
}

void kve_warp(const unsigned char* jpg, int len, const float* pts, int w, int h, int quality, kve_buf* out,
              const unsigned char* ref, int rlen, float* ncc, float* edge, char* err) {
	std::memset(out, 0, sizeof(*out));
	char* failure = out->err;
	try {
		cv::Mat img = decode(jpg, len);
		if (img.empty()) {
			set_err(out->err, "cannot decode image");
			return;
		}
		std::vector<cv::Point2f> src(4), dst = {{0, 0}, {(float)w, 0}, {(float)w, (float)h}, {0, (float)h}};
		for (int i = 0; i < 4; i++) src[i] = cv::Point2f(pts[2 * i], pts[2 * i + 1]);
		cv::Mat M = cv::getPerspectiveTransform(src, dst), warped;
		cv::warpPerspective(img, warped, M, cv::Size(w, h), cv::INTER_LINEAR, cv::BORDER_REPLICATE);
		if (quality > 0 && !encode(warped, quality, out)) return;
		if (ref) {
			failure = err;
			cv::Mat gray;
			cv::cvtColor(warped, gray, cv::COLOR_BGR2GRAY);
			compare_gray(decode(ref, rlen, cv::IMREAD_GRAYSCALE), gray, ncc, edge, err);
		}
	} catch (const cv::Exception& e) {
		set_err(failure, e.what());
	}
}

void kve_overlay(const unsigned char* jpg, int len, const kve_quad* q, int quality, kve_buf* out) {
	std::memset(out, 0, sizeof(*out));
	try {
		cv::Mat img = decode(jpg, len);
		if (img.empty()) {
			set_err(out->err, "cannot decode image");
			return;
		}
		int t = std::max(2, img.cols / 480);
		if (q->box[2] > 0) {
			cv::rectangle(img, cv::Rect((int)q->box[0], (int)q->box[1], (int)q->box[2], (int)q->box[3]),
			              cv::Scalar(0, 140, 255), t);
			std::string lab = (q->cls == 63 ? "laptop " : q->cls == 62 ? "screen " : "") +
			                  std::to_string((int)(q->conf * 100)) + "%";
			cv::putText(img, lab, cv::Point((int)q->box[0], std::max(20, (int)q->box[1] - 8)),
			            cv::FONT_HERSHEY_SIMPLEX, 0.6 * t, cv::Scalar(0, 140, 255), t);
		}
		if (q->found) {
			std::vector<cv::Point> p;
			for (int i = 0; i < 4; i++) p.emplace_back((int)q->pts[2 * i], (int)q->pts[2 * i + 1]);
			std::vector<std::vector<cv::Point>> ps = {p};
			cv::polylines(img, ps, true, cv::Scalar(60, 220, 60), t + 1);
		}
		encode(img, quality, out);
	} catch (const cv::Exception& e) {
		set_err(out->err, e.what());
	}
}

void kve_compare(const unsigned char* a, int alen, const unsigned char* b, int blen, float* ncc, float* edge,
                 char* err) {
	*ncc = 0;
	*edge = 0;
	err[0] = 0;
	try {
		cv::Mat A = decode(a, alen, cv::IMREAD_GRAYSCALE), B = decode(b, blen, cv::IMREAD_GRAYSCALE);
		compare_gray(A, B, ncc, edge, err);
	} catch (const cv::Exception& e) {
		set_err(err, e.what());
	}
}

} // extern "C"
