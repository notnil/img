package av1

type modeCDF struct {
	uvMode            [2][nIntraPredModes][nUvIntraPredModes + 2]uint16
	partition         [nBlLevels][4][nPartitions + 6]uint16
	cflAlpha          [6][16]uint16
	txtpInter1        [2][16]uint16
	txtpInter2        [12 + 4]uint16
	txtpIntra1        [2][nIntraPredModes][7 + 1]uint16
	txtpIntra2        [3][nIntraPredModes][5 + 3]uint16
	cflSign           [8]uint16
	angleDelta        [8][8]uint16
	filterIntra       [5 + 3]uint16
	segID             [3][maxSegments]uint16
	palSz             [2][7][7 + 1]uint16
	colorMap          [2][7][5][8]uint16
	txsz              [nTxSizes - 1][3][4]uint16
	deltaQ            [4]uint16
	deltaLf           [5][4]uint16
	restoreSwitchable [3 + 1]uint16
	restoreWiener     [2]uint16
	restoreSgrproj    [2]uint16
	txtpInter3        [4][2]uint16
	useFilterIntra    [nBsSizes][2]uint16
	txpart            [7][3][2]uint16
	skip              [3][2]uint16
	palY              [7][3][2]uint16
	palUv             [2][2]uint16
}

type coefCDF struct {
	eobBin16   [2][2][5 + 3]uint16
	eobBin32   [2][2][6 + 2]uint16
	eobBin64   [2][2][7 + 1]uint16
	eobBin128  [2][2][8 + 0]uint16
	eobBin256  [2][2][9 + 7]uint16
	eobBin512  [2][10 + 6]uint16
	eobBin1024 [2][11 + 5]uint16
	eobBaseTok [nTxSizes][2][4][4]uint16
	baseTok    [nTxSizes][2][41][4]uint16
	brTok      [4][2][21][4]uint16
	eobHiBit   [nTxSizes][2][9][2]uint16
	skip       [nTxSizes][13][2]uint16
	dcSign     [2][3][2]uint16
}

type mvCDF struct {
	classes  [11 + 5]uint16
	sign     [2]uint16
	class0   [2]uint16
	class0Fp [2][4]uint16
	class0Hp [2]uint16
	classN   [10][2]uint16
	classNFp [4]uint16
	classNHp [2]uint16
}

type mvDefaults struct {
	comp  mvCDF
	joint [4]uint16
}

type defaultModeCDF struct {
	m       modeCDF
	intrabc [2]uint16
	mv      mvDefaults
	kfym    [5][5][nIntraPredModes + 3]uint16
}

// cdfs holds the adaptive distributions of one tile. Each is stored as 32768
// minus the cumulative probability, followed by the adaptation counter.
type cdfs struct {
	coef    coefCDF
	m       modeCDF
	intrabc [2]uint16
	mvJoint [4]uint16
	mvComp  [2]mvCDF
	kfym    [5][5][nIntraPredModes + 3]uint16
}

func (c *cdfs) init(qidx int) {
	q := 0
	for _, lim := range [3]int{20, 60, 120} {
		if qidx > lim {
			q++
		}
	}
	c.coef = defaultCoefCdf[q]
	c.m = defaultModes.m
	c.intrabc = defaultModes.intrabc
	c.mvJoint = defaultModes.mv.joint
	c.mvComp = [2]mvCDF{defaultModes.mv.comp, defaultModes.mv.comp}
	c.kfym = defaultModes.kfym
}
