package geotiff

import "math"

// gdalChecksum implements GDALChecksumImage for one band, so that tests can
// compare against the checksums published in GDAL's autotest suite.
func gdalChecksum(vals []float64, isFloat bool) int {
	primes := [11]int32{7, 11, 13, 17, 19, 23, 29, 31, 37, 41, 43}
	sum := int32(0)
	ip := 0
	for _, v := range vals {
		var n int32
		if isFloat {
			switch {
			case math.IsNaN(v) || math.IsInf(v, 0):
				n = math.MinInt32
			case v+0.5 < -2147483647.0:
				n = -2147483647
			case v+0.5 > 2147483647:
				n = 2147483647
			default:
				n = int32(math.Floor(v + 0.5))
			}
		} else {
			n = int32(max(min(v, math.MaxInt32), math.MinInt32))
		}
		sum += n % primes[ip]
		ip++
		if ip > 10 {
			ip = 0
		}
		sum &= 0xffff
	}
	return int(sum)
}
