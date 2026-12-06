<?xml version="1.0" encoding="UTF-8"?>
<SCL xmlns="http://www.iec.ch/61850/2003/SCL" version="2007" revision="B" release="4">
  <!-- Bind UDP addresses and provision the lab HMAC key in IEDLab. -->
  <Header id="RoutableLab"/>
  <Communication>
    <SubNetwork name="Lab">
      <ConnectedAP iedName="BayIED" apName="S1">
        <GSE ldInst="CTRL" cbName="Position">
          <Address><P type="APPID">1001</P></Address>
          <MinTime unit="s" multiplier="m">20</MinTime>
          <MaxTime unit="s" multiplier="m">250</MaxTime>
        </GSE>
      </ConnectedAP>
      <ConnectedAP iedName="MUA" apName="AP1">
        <SMV ldInst="MU" cbName="Current">
          <Address><P type="APPID">4001</P></Address>
        </SMV>
      </ConnectedAP>
    </SubNetwork>
  </Communication>
  <IED name="BayIED">
    <AccessPoint name="S1">
      <Server>
        <Authentication/>
        <LDevice inst="CTRL">
          <LN0 lnClass="LLN0" inst="" lnType="LLN0_Route">
            <DataSet name="dsPosition">
              <FCDA ldInst="CTRL" lnClass="XCBR" lnInst="1" doName="Pos" daName="stVal" fc="ST"/>
              <FCDA ldInst="CTRL" lnClass="XCBR" lnInst="1" doName="Pos" daName="q" fc="ST"/>
              <FCDA ldInst="CTRL" lnClass="XCBR" lnInst="1" doName="Pos" daName="t" fc="ST"/>
            </DataSet>
            <GSEControl name="Position" type="GOOSE" appID="BayPosition" datSet="dsPosition" confRev="1" securityEnable="Signature">
              <Protocol mustUnderstand="true">R-GOOSE</Protocol>
            </GSEControl>
          </LN0>
          <LN lnClass="XCBR" inst="1" lnType="XCBR_Route"/>
        </LDevice>
      </Server>
    </AccessPoint>
  </IED>
  <IED name="MUA">
    <AccessPoint name="AP1">
      <Server>
        <Authentication/>
        <LDevice inst="MU">
          <LN0 lnClass="LLN0" inst="" lnType="LLN0_Route">
            <DataSet name="dsCurrent">
              <FCDA ldInst="MU" lnClass="TCTR" lnInst="1" doName="Amp" daName="instMag" fc="MX"/>
              <FCDA ldInst="MU" lnClass="TCTR" lnInst="1" doName="Amp" daName="q" fc="MX"/>
            </DataSet>
            <SampledValueControl name="Current" smvID="MUA_Current" datSet="dsCurrent" confRev="1" smpRate="80" nofASDU="2" smpMod="SmpPerSec" securityEnable="Signature">
              <SmvOpts refreshTime="false" sampleSynchronized="true" sampleRate="true" dataSet="false" security="false"/>
              <Protocol mustUnderstand="true">R-SV</Protocol>
            </SampledValueControl>
          </LN0>
          <LN lnClass="TCTR" inst="1" lnType="TCTR_Route"/>
        </LDevice>
      </Server>
    </AccessPoint>
  </IED>
  <DataTypeTemplates>
    <LNodeType id="LLN0_Route" lnClass="LLN0">
      <DO name="Beh" type="RouteBehaviour"/>
    </LNodeType>
    <LNodeType id="XCBR_Route" lnClass="XCBR">
      <DO name="Pos" type="RoutePosition"/>
    </LNodeType>
    <LNodeType id="TCTR_Route" lnClass="TCTR">
      <DO name="Amp" type="RouteCurrent"/>
    </LNodeType>
    <DOType id="RouteBehaviour" cdc="ENS">
      <DA name="stVal" bType="Enum" type="RouteMode" fc="ST"><Val>on</Val></DA>
      <DA name="q" bType="Quality" fc="ST"/>
      <DA name="t" bType="Timestamp" fc="ST"/>
    </DOType>
    <DOType id="RoutePosition" cdc="DPC">
      <DA name="stVal" bType="Dbpos" fc="ST" dchg="true"/>
      <DA name="q" bType="Quality" fc="ST" qchg="true"/>
      <DA name="t" bType="Timestamp" fc="ST"/>
    </DOType>
    <DOType id="RouteCurrent" cdc="SAV">
      <DA name="instMag" bType="Struct" type="RouteAnalogue" fc="MX" dchg="true"/>
      <DA name="q" bType="Quality" fc="MX" qchg="true"/>
      <DA name="t" bType="Timestamp" fc="MX"/>
    </DOType>
    <DAType id="RouteAnalogue"><BDA name="i" bType="INT32"/></DAType>
    <EnumType id="RouteMode"><EnumVal ord="1">on</EnumVal></EnumType>
  </DataTypeTemplates>
</SCL>
